package syncclient

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultChunkSize is the resumable-upload chunk size. Files up to this size use one streamed PUT.
var DefaultChunkSize int64 = 8 << 20

// RetryBackoff is the base delay between chunk retries (tests shorten it).
var RetryBackoff = time.Second

// ---------------------------------------------------------------------------
// bandwidth limiter
// ---------------------------------------------------------------------------

// RateLimiter is a tiny shared token-bucket style throttle (bytes per second).
type RateLimiter struct {
	mu   sync.Mutex
	bps  int64
	next time.Time
}

func (l *RateLimiter) SetKBps(k int) {
	l.mu.Lock()
	l.bps = int64(k) * 1024
	l.mu.Unlock()
}

func (l *RateLimiter) Take(n int) {
	if l == nil || n <= 0 {
		return
	}
	l.mu.Lock()
	if l.bps <= 0 {
		l.mu.Unlock()
		return
	}
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	wait := l.next.Sub(now)
	l.next = l.next.Add(time.Duration(float64(n) / float64(l.bps) * float64(time.Second)))
	l.mu.Unlock()
	if wait > 0 {
		time.Sleep(wait)
	}
}

type limitedReader struct {
	r io.Reader
	l *RateLimiter
}

func (lr *limitedReader) Read(p []byte) (int, error) {
	if len(p) > 32*1024 {
		p = p[:32*1024]
	}
	n, err := lr.r.Read(p)
	lr.l.Take(n)
	return n, err
}

func throttle(r io.Reader, l *RateLimiter) io.Reader {
	if l == nil {
		return r
	}
	return &limitedReader{r: r, l: l}
}

// ---------------------------------------------------------------------------
// client
// ---------------------------------------------------------------------------

type Client struct {
	BaseURL     string
	Token       string
	HTTP        *http.Client // JSON API calls (short timeout)
	Transfer    *http.Client // blob transfers (no overall timeout)
	UpLimiter   *RateLimiter // upload throttle (nil = unlimited)
	DownLimiter *RateLimiter // download throttle (nil = unlimited)
	ChunkSize   int64
}

func NewClient(baseURL, token string) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 90 * time.Second
	return &Client{
		BaseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:     strings.TrimSpace(token),
		HTTP:      &http.Client{Timeout: 45 * time.Second, Transport: tr},
		Transfer:  &http.Client{Transport: tr},
		ChunkSize: DefaultChunkSize,
	}
}

// SetProxy routes all traffic through an explicit proxy URL (empty = honour HTTP(S)_PROXY env).
func (c *Client) SetProxy(proxyURL string) error {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return nil
	}
	u, err := url.Parse(proxyURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid proxy url: %q", proxyURL)
	}
	if tr, ok := c.HTTP.Transport.(*http.Transport); ok {
		tr.Proxy = http.ProxyURL(u)
	}
	return nil
}

type Workspace struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	RootID string `json:"root_id"`
	Role   string `json:"role"`
}

type MeResponse struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	User        struct {
		ID          string `json:"id"`
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
	} `json:"user"`
	Workspaces []Workspace `json:"workspaces"`
}

func (m *MeResponse) EmailOr(fallback string) string {
	if m.Email != "" {
		return m.Email
	}
	if m.User.Email != "" {
		return m.User.Email
	}
	return fallback
}

type RemoteNode struct {
	ID          string `json:"id"`
	ParentID    string `json:"parent_id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Size        int64  `json:"size"`
	ContentHash string `json:"content_hash"`
	UpdatedAt   string `json:"updated_at"`
	// AllowDownload 为 false 时，文件只能在网页端查看/编辑，不得落到本地。
	// 旧版服务端不返回该字段（nil），按允许处理以保持兼容。
	AllowDownload *bool `json:"allow_download,omitempty"`
	CanEdit       *bool `json:"can_edit,omitempty"`
}

// DownloadAllowed 报告该文件是否允许下载到本地。
func (r RemoteNode) DownloadAllowed() bool { return r.AllowDownload == nil || *r.AllowDownload }

// OfficeSession 是网页端编辑会话（POST /api/v1/nodes/{id}/office/session）的子集。
type OfficeSession struct {
	EditorMode string `json:"editor_mode"`
	Mode       string `json:"mode"` // view | edit
	EditorURL  string `json:"editor_url"`
	Message    string `json:"message"`
	Filename   string `json:"filename"`
}

// OpensOnline 报告该会话是否有可用的网页编辑器（不支持的类型 editor_url 也会返回，但不可用）。
func (s OfficeSession) OpensOnline() bool {
	switch s.EditorMode {
	case "builtin_text", "wasm_office", "web_office", "document_server":
		return s.EditorURL != ""
	}
	return false
}

// OpenOfficeSession 创建网页编辑会话（设备令牌即可；会话凭据放在 editor_url 的 ?session= 中）。
func (c *Client) OpenOfficeSession(nodeID string) (*OfficeSession, error) {
	var s OfficeSession
	if err := c.doJSON("POST", "/api/v1/nodes/"+url.PathEscape(nodeID)+"/office/session", map[string]any{}, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// APIError is a non-2xx response from the server.
type APIError struct {
	Method, Path string
	Status       int
	Message      string
	Body         []byte
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s %s -> %d: %s", e.Method, e.Path, e.Status, e.Message)
	}
	return fmt.Sprintf("%s %s -> %d", e.Method, e.Path, e.Status)
}

type Tenant struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TenantRequiredError is returned when one login matches several organisations.
type TenantRequiredError struct{ Tenants []Tenant }

func (e *TenantRequiredError) Error() string {
	names := make([]string, 0, len(e.Tenants))
	for _, t := range e.Tenants {
		names = append(names, fmt.Sprintf("%s (%s)", t.Name, t.ID))
	}
	return "该账号属于多个组织，请选择其一: " + strings.Join(names, "; ")
}

func (c *Client) newReq(method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequest(method, c.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return req, nil
}

func (c *Client) doJSON(method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := c.newReq(method, path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 300 {
		var er struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &er)
		msg := er.Error
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return &APIError{Method: method, Path: path, Status: resp.StatusCode, Message: msg, Body: raw}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Login authenticates (single-organisation accounts) and mints a long-lived device token.
func (c *Client) Login(email, password, deviceName string) (string, *MeResponse, error) {
	return c.LoginTenant(email, password, "", deviceName)
}

// LoginTenant authenticates against a specific organisation. If the account belongs to several
// organisations and tenantID is empty, a *TenantRequiredError listing them is returned.
func (c *Client) LoginTenant(email, password, tenantID, deviceName string) (string, *MeResponse, error) {
	payload := map[string]string{"email": email, "password": password}
	if tenantID != "" {
		payload["tenant_id"] = tenantID
	}
	var lr struct {
		Token string `json:"token"`
	}
	if err := c.doJSON("POST", "/api/v1/auth/login", payload, &lr); err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == 409 {
			var multi struct {
				Tenants []Tenant `json:"tenants"`
			}
			if json.Unmarshal(ae.Body, &multi) == nil && len(multi.Tenants) > 0 {
				return "", nil, &TenantRequiredError{Tenants: multi.Tenants}
			}
		}
		return "", nil, err
	}
	c.Token = lr.Token
	if deviceName == "" {
		host, _ := os.Hostname()
		deviceName = "Fasteda Tray (" + host + ")"
	}
	var tr struct {
		Token string `json:"token"`
	}
	if err := c.doJSON("POST", "/api/v1/api-tokens", map[string]any{
		"name":        deviceName,
		"expire_days": 365,
	}, &tr); err == nil && tr.Token != "" {
		c.Token = tr.Token
	}
	me, err := c.Me()
	return c.Token, me, err
}

// RedeemPairing exchanges a one-time pairing code (generated in the web UI or embedded in the
// downloaded package) for a long-lived device token, so no account password is needed.
func (c *Client) RedeemPairing(code, deviceName string) (string, *MeResponse, error) {
	var out struct {
		Token string `json:"token"`
	}
	if deviceName == "" {
		host, _ := os.Hostname()
		deviceName = host
	}
	if err := c.doJSON("POST", "/api/v1/client/pair/redeem", map[string]string{"code": code, "device_name": deviceName, "os": runtime.GOOS}, &out); err != nil {
		return "", nil, err
	}
	c.Token = out.Token
	me, err := c.Me()
	return c.Token, me, err
}

// LatestClient asks the server which client version it distributes.
type LatestClient struct {
	Version   string `json:"version"`
	Platforms []struct {
		ID        string `json:"id"`
		OS        string `json:"os"`
		Arch      string `json:"arch"`
		URL       string `json:"url"`
		Available bool   `json:"available"`
		Size      int64  `json:"size"`
	} `json:"platforms"`
}

func (c *Client) LatestClient() (*LatestClient, error) {
	var out LatestClient
	if err := c.doJSON("GET", "/api/v1/client/info", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Me() (*MeResponse, error) {
	var me MeResponse
	if err := c.doJSON("GET", "/api/v1/me", nil, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

func (c *Client) ListChildren(nodeID string) ([]RemoteNode, error) {
	var resp struct {
		Items []RemoteNode `json:"items"`
	}
	if err := c.doJSON("GET", "/api/v1/nodes/"+url.PathEscape(nodeID)+"/children", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

func (c *Client) Stamp(wsID string) (string, error) {
	var resp struct {
		Stamp string `json:"stamp"`
	}
	if err := c.doJSON("GET", "/api/v1/workspaces/"+url.PathEscape(wsID)+"/stamp", nil, &resp); err != nil {
		return "", err
	}
	return resp.Stamp, nil
}

func (c *Client) Mkdir(parentID, name string) (string, error) {
	var resp struct {
		ID string `json:"id"`
	}
	err := c.doJSON("POST", "/api/v1/nodes/"+url.PathEscape(parentID)+"/mkdir", map[string]string{"name": name}, &resp)
	return resp.ID, err
}

func (c *Client) TrashNode(nodeID string) error {
	return c.doJSON("POST", "/api/v1/nodes/"+url.PathEscape(nodeID)+"/trash", nil, nil)
}

func (c *Client) MoveNode(nodeID, parentID string) error {
	return c.doJSON("POST", "/api/v1/nodes/"+url.PathEscape(nodeID)+"/move", map[string]string{"parent_id": parentID}, nil)
}

func (c *Client) RenameNode(nodeID, name string) error {
	return c.doJSON("POST", "/api/v1/nodes/"+url.PathEscape(nodeID)+"/rename", map[string]string{"name": name}, nil)
}

// resolveURL rewrites server-advertised /api/v1/... URLs against c.BaseURL so clients keep working
// behind reverse proxies or when the server's public URL differs from the address we dialled.
func (c *Client) resolveURL(raw string) string {
	if strings.HasPrefix(raw, "/") {
		return c.BaseURL + raw
	}
	if u, err := url.Parse(raw); err == nil && strings.HasPrefix(u.Path, "/api/v1/") {
		if u.RawQuery != "" {
			return c.BaseURL + u.Path + "?" + u.RawQuery
		}
		return c.BaseURL + u.Path
	}
	return raw
}

// ---------------------------------------------------------------------------
// uploads (streamed, chunked, resumable)
// ---------------------------------------------------------------------------

// PendingUpload is the persisted state of an interrupted upload so it can resume after a restart.
type PendingUpload struct {
	UploadID  string `json:"upload_id"`
	UploadURL string `json:"upload_url"`
	ChunkURL  string `json:"chunk_url"`
	StatusURL string `json:"status_url"`
	Hash      string `json:"hash"`
	Size      int64  `json:"size"`
	ParentID  string `json:"parent_id"`
	Name      string `json:"name"`
}

func HashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// UploadBytes is a convenience wrapper for small in-memory payloads (tests, conflict copies).
func (c *Client) UploadBytes(parentID, name string, data []byte, overwrite bool) (string, string, error) {
	tmp, err := os.CreateTemp("", "fasteda-up-*")
	if err != nil {
		return "", "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", "", err
	}
	tmp.Close()
	return c.UploadFile(parentID, name, tmp.Name(), "", overwrite, nil, nil)
}

// UploadFile streams a local file to the server. Small files use one PUT; larger files are sent in
// chunks and an interrupted transfer resumes from the server-side offset. `resume` (optional) is a
// previously saved PendingUpload; `save` (optional) is called with the live session (nil when done).
func (c *Client) UploadFile(parentID, name, localPath, hash string, overwrite bool, resume *PendingUpload, save func(*PendingUpload)) (nodeID, finalHash string, err error) {
	f, err := os.Open(localPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", "", err
	}
	size := st.Size()
	if hash == "" {
		if hash, _, err = HashFile(localPath); err != nil {
			return "", "", err
		}
	}
	chunk := c.ChunkSize
	if chunk <= 0 {
		chunk = DefaultChunkSize
	}

	var up *PendingUpload
	var offset int64
	if resume != nil && resume.Hash == hash && resume.Size == size && resume.ParentID == parentID && resume.Name == name && resume.StatusURL != "" {
		if off, serr := c.uploadOffset(resume.StatusURL); serr == nil {
			up, offset = resume, off
		} else if doneID, doneHash, cerr := c.completeUpload(resume.UploadID); cerr == nil {
			// the previous attempt actually finished uploading; just publish it
			if save != nil {
				save(nil)
			}
			return doneID, doneHash, nil
		}
	}
	if up == nil {
		var ir struct {
			UploadID  string `json:"upload_id"`
			UploadURL string `json:"upload_url"`
			ChunkURL  string `json:"chunk_url"`
			StatusURL string `json:"status_url"`
		}
		if err = c.doJSON("POST", "/api/v1/nodes/"+url.PathEscape(parentID)+"/uploads", map[string]any{
			"filename":     name,
			"size":         size,
			"content_hash": hash,
			"overwrite":    overwrite,
		}, &ir); err != nil {
			return "", hash, err
		}
		up = &PendingUpload{UploadID: ir.UploadID, UploadURL: ir.UploadURL, ChunkURL: ir.ChunkURL, StatusURL: ir.StatusURL,
			Hash: hash, Size: size, ParentID: parentID, Name: name}
		offset = 0
	}
	if save != nil && size > chunk {
		save(up)
	}

	if size <= chunk && offset == 0 {
		if err = c.putWhole(up.UploadURL, f, size); err != nil {
			return "", hash, err
		}
	} else {
		if err = c.putChunks(up, f, size, offset, chunk); err != nil {
			return "", hash, err
		}
	}
	id, h, err := c.completeUpload(up.UploadID)
	if err != nil {
		return "", hash, err
	}
	if save != nil {
		save(nil)
	}
	if h == "" {
		h = hash
	}
	return id, h, nil
}

func (c *Client) completeUpload(uploadID string) (string, string, error) {
	var done struct {
		ID          string `json:"id"`
		ContentHash string `json:"content_hash"`
	}
	if err := c.doJSON("POST", "/api/v1/uploads/"+url.PathEscape(uploadID)+"/complete", nil, &done); err != nil {
		return "", "", err
	}
	return done.ID, done.ContentHash, nil
}

func (c *Client) uploadOffset(statusURL string) (int64, error) {
	req, err := http.NewRequest("GET", c.resolveURL(statusURL), nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("upload status -> %d", resp.StatusCode)
	}
	var s struct {
		Offset int64 `json:"offset"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return 0, err
	}
	return s.Offset, nil
}

func (c *Client) putWhole(putURL string, f *os.File, size int64) error {
	body := io.Reader(http.NoBody)
	if size > 0 {
		body = throttle(io.NewSectionReader(f, 0, size), c.UpLimiter)
	}
	req, err := http.NewRequest("PUT", c.resolveURL(putURL), body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	resp, err := c.Transfer.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("upload PUT -> %d %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func (c *Client) putChunks(up *PendingUpload, f *os.File, size, offset, chunk int64) error {
	retries := 0
	for offset < size {
		n := chunk
		if size-offset < n {
			n = size - offset
		}
		u := c.resolveURL(up.ChunkURL) + "&offset=" + strconv.FormatInt(offset, 10)
		req, err := http.NewRequest("PATCH", u, throttle(io.NewSectionReader(f, offset, n), c.UpLimiter))
		if err != nil {
			return err
		}
		req.ContentLength = n
		resp, err := c.Transfer.Do(req)
		if err != nil {
			if retries++; retries > 3 {
				return err
			}
			time.Sleep(time.Duration(retries) * RetryBackoff)
			if off, serr := c.uploadOffset(up.StatusURL); serr == nil {
				offset = off
			}
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		var cr struct {
			Offset int64 `json:"offset"`
			Done   bool  `json:"done"`
		}
		_ = json.Unmarshal(raw, &cr)
		switch {
		case resp.StatusCode == 409:
			// server holds a different offset (e.g. a retried chunk landed); re-align
			offset = cr.Offset
		case resp.StatusCode >= 300:
			if retries++; retries > 3 {
				return fmt.Errorf("upload chunk -> %d %s", resp.StatusCode, strings.TrimSpace(string(raw)))
			}
			time.Sleep(time.Duration(retries) * RetryBackoff)
			if off, serr := c.uploadOffset(up.StatusURL); serr == nil {
				offset = off
			}
		default:
			retries = 0
			offset = cr.Offset
			if cr.Done {
				return nil
			}
		}
	}
	return nil
}

// DownloadFile downloads a remote file atomically to destPath and returns its SHA-256 and size.
func (c *Client) DownloadFile(nodeID, destPath string) (string, int64, error) {
	var dl struct {
		URL string `json:"url"`
	}
	if err := c.doJSON("GET", "/api/v1/nodes/"+url.PathEscape(nodeID)+"/download", nil, &dl); err != nil {
		return "", 0, err
	}
	req, err := http.NewRequest("GET", c.resolveURL(dl.URL), nil)
	if err != nil {
		return "", 0, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.Transfer.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", 0, fmt.Errorf("download blob -> %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return "", 0, err
	}
	tmpPath := destPath + ".fasteda-tmp"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), throttle(resp.Body, c.DownLimiter))
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		if err != nil {
			return "", 0, err
		}
		return "", 0, closeErr
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
