package syncclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// persisted state
// ---------------------------------------------------------------------------

type SyncEntry struct {
	NodeID      string `json:"node_id"`
	Hash        string `json:"hash"`
	Size        int64  `json:"size"`
	MTimeNs     int64  `json:"mtime_ns,omitempty"`
	Placeholder bool   `json:"placeholder,omitempty"`
	WebOnly     bool   `json:"web_only,omitempty"` // 禁止下载：仅网页端可打开，本地不保留内容
}

type SyncState struct {
	Files   map[string]SyncEntry      `json:"files"`
	Dirs    map[string]string         `json:"dirs,omitempty"`
	Uploads map[string]*PendingUpload `json:"uploads,omitempty"`
}

func newState() *SyncState {
	return &SyncState{Files: map[string]SyncEntry{}, Dirs: map[string]string{}, Uploads: map[string]*PendingUpload{}}
}

type SyncEvent struct {
	Time    string `json:"time"`
	Action  string `json:"action"` // upload | download | conflict | move | placeholder | delete_local | delete_remote | info | error
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

type StatusSnapshot struct {
	State         string `json:"state"` // idle | syncing | paused | unconfigured | error
	ServerURL     string `json:"server_url"`
	UserEmail     string `json:"user_email"`
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
	LocalDir      string `json:"local_dir"`
	Paused        bool   `json:"paused"`
	IntervalSec   int    `json:"interval_sec"`
	SyncedFiles   int    `json:"synced_files"`
	CloudOnly     int    `json:"cloud_only"`
	Uploaded      int    `json:"uploaded"`
	Downloaded    int    `json:"downloaded"`
	Moved         int    `json:"moved"`
	Conflicts     int    `json:"conflicts"`
	LastSyncAt    string `json:"last_sync_at"`
	LastError     string `json:"last_error"`
	Current       string `json:"current,omitempty"` // file being transferred
	Watching      bool   `json:"watching"`
	// LoggedIn is true when credentials are stored; AuthExpired when the server rejected them (401/403).
	LoggedIn     bool        `json:"logged_in"`
	AuthExpired  bool        `json:"auth_expired"`
	TokenStorage string      `json:"token_storage"`
	Logs         []SyncEvent `json:"logs"`
}

type Engine struct {
	mu        sync.Mutex
	syncMu    sync.Mutex
	cfgPath   string
	statePath string
	cfg       *Config
	state     *SyncState

	status     string
	uploaded   int
	downloaded int
	moved      int
	conflicts  int
	synced     int
	cloudOnly  int
	current    string
	lastSyncAt time.Time
	lastError  string
	authFailed bool // the server rejected the stored credentials
	logs       []SyncEvent
	lastStamp  string

	ig       *Ignorer
	igFile   string
	upLim    *RateLimiter
	downLim  *RateLimiter
	watcher  *dirWatcher
	watchDir string

	onStatus  func(StatusSnapshot)
	triggerCh chan struct{}
	stopCh    chan struct{}
}

func NewEngine(cfgPath, statePath string, cfg *Config) *Engine {
	e := &Engine{
		cfgPath:   cfgPath,
		statePath: statePath,
		cfg:       cfg,
		state:     newState(),
		status:    "idle",
		upLim:     &RateLimiter{},
		downLim:   &RateLimiter{},
		triggerCh: make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
	}
	cfg.MigrateBandwidth()
	e.upLim.SetKBps(cfg.UploadKBps)
	e.downLim.SetKBps(cfg.DownloadKBps)
	e.refreshIgnorer()
	if cfg.Paused {
		e.status = "paused"
	} else if cfg.Token == "" || cfg.RootID == "" {
		e.status = "unconfigured"
	}
	e.loadState()
	e.recount()
	return e
}

func (e *Engine) SetStatusCallback(fn func(StatusSnapshot)) {
	e.mu.Lock()
	e.onStatus = fn
	e.mu.Unlock()
}

func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return *e.cfg
}

func (e *Engine) UpdateConfig(fn func(*Config)) error {
	e.mu.Lock()
	oldTok := e.cfg.Token
	fn(e.cfg)
	if e.cfg.Token != oldTok {
		e.authFailed = false
	}
	if e.cfg.IntervalSec < 5 {
		e.cfg.IntervalSec = 60
	}
	if e.cfg.Paused {
		e.status = "paused"
	} else if e.cfg.Token == "" || e.cfg.RootID == "" {
		e.status = "unconfigured"
	} else if e.status == "paused" || e.status == "unconfigured" {
		e.status = "idle"
	}
	cp := *e.cfg
	e.mu.Unlock()
	e.upLim.SetKBps(cp.UploadKBps)
	e.downLim.SetKBps(cp.DownloadKBps)
	e.refreshIgnorer()
	var err error
	if e.cfgPath != "" {
		err = SaveConfig(e.cfgPath, &cp)
		e.mu.Lock()
		e.cfg.TokenStorage = cp.TokenStorage
		e.mu.Unlock()
	}
	e.emitStatus()
	return err
}

func (e *Engine) TriggerSync() {
	select {
	case e.triggerCh <- struct{}{}:
	default:
	}
}

func (e *Engine) newClient(cfg Config) *Client {
	c := NewClient(cfg.ServerURL, cfg.Token)
	c.UpLimiter, c.DownLimiter = e.upLim, e.downLim
	_ = c.SetProxy(cfg.Proxy)
	return c
}

// Client returns an authenticated API client built from the current config.
func (e *Engine) Client() *Client { return e.newClient(e.Config()) }

func (e *Engine) refreshIgnorer() {
	cfg := e.Config()
	content := ""
	if cfg.LocalDir != "" {
		if b, err := os.ReadFile(filepath.Join(cfg.LocalDir, ".fasteda-ignore")); err == nil {
			content = string(b)
		}
	}
	ig := NewIgnorer(cfg.IgnorePatterns, content)
	e.mu.Lock()
	e.ig = ig
	e.igFile = content
	e.mu.Unlock()
}

func (e *Engine) skipFn() func(rel string, isDir bool) bool {
	return func(rel string, isDir bool) bool {
		e.mu.Lock()
		ig := e.ig
		ex := e.cfg.ExcludedPaths
		e.mu.Unlock()
		if rel == "" {
			return false
		}
		return ig.Match(rel, isDir) || pathExcluded(rel, ex)
	}
}

// Start launches the sync loop: an initial pass, then passes triggered by (a) local filesystem
// events, (b) a cheap remote change stamp polled every few seconds and (c) a periodic full reconcile.
func (e *Engine) Start() {
	go func() {
		time.Sleep(500 * time.Millisecond)
		if !e.Config().Paused {
			_ = e.SyncOnce()
		}
		lastFull := time.Now()
		poll := time.NewTicker(8 * time.Second)
		defer poll.Stop()
		for {
			e.ensureWatcher()
			select {
			case <-e.stopCh:
				e.closeWatcher()
				return
			case <-e.triggerCh:
				_ = e.SyncOnce()
				lastFull = time.Now()
			case <-poll.C:
				cfg := e.Config()
				if cfg.Paused || cfg.Token == "" || cfg.RootID == "" {
					continue
				}
				if time.Since(lastFull) >= time.Duration(cfg.IntervalSec)*time.Second {
					_ = e.SyncOnce()
					lastFull = time.Now()
					continue
				}
				if e.remoteChanged(cfg) {
					_ = e.SyncOnce()
					lastFull = time.Now()
				}
			}
		}
	}()
}

func (e *Engine) remoteChanged(cfg Config) bool {
	if cfg.WorkspaceID == "" {
		return false
	}
	stamp, err := e.newClient(cfg).Stamp(cfg.WorkspaceID)
	if err != nil {
		return false
	}
	e.mu.Lock()
	changed := e.lastStamp != "" && stamp != e.lastStamp
	e.mu.Unlock()
	return changed
}

func (e *Engine) ensureWatcher() {
	cfg := e.Config()
	e.mu.Lock()
	cur, dir := e.watcher, e.watchDir
	e.mu.Unlock()
	if cfg.Paused || cfg.Token == "" || cfg.RootID == "" || cfg.LocalDir == "" {
		e.closeWatcher()
		return
	}
	if cur != nil && dir == cfg.LocalDir {
		return
	}
	e.closeWatcher()
	_ = os.MkdirAll(cfg.LocalDir, 0o755)
	w, err := newDirWatcher(cfg.LocalDir, e.skipFn(), e.TriggerSync)
	if err != nil {
		e.addLog("info", "", "文件系统监听不可用，改用定时扫描: "+err.Error())
		return
	}
	if n := w.Failed(); n > 0 {
		e.addLog("info", "", fmt.Sprintf("%d 个目录无法监听（inotify 上限?），已由定时扫描兜底", n))
	}
	e.mu.Lock()
	e.watcher, e.watchDir = w, cfg.LocalDir
	e.mu.Unlock()
	e.emitStatus()
}

func (e *Engine) closeWatcher() {
	e.mu.Lock()
	w := e.watcher
	e.watcher, e.watchDir = nil, ""
	e.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

func (e *Engine) Stop() {
	select {
	case <-e.stopCh:
	default:
		close(e.stopCh)
	}
	e.closeWatcher()
}

func (e *Engine) Snapshot() StatusSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	logsCopy := make([]SyncEvent, len(e.logs))
	copy(logsCopy, e.logs)
	lastSync := ""
	if !e.lastSyncAt.IsZero() {
		lastSync = e.lastSyncAt.Format("2006-01-02 15:04:05")
	}
	ts := e.cfg.TokenStorage
	if e.cfg.Token != "" && ts == "" {
		ts = "file"
	}
	return StatusSnapshot{
		State:         e.status,
		ServerURL:     e.cfg.ServerURL,
		UserEmail:     e.cfg.UserEmail,
		WorkspaceID:   e.cfg.WorkspaceID,
		WorkspaceName: e.cfg.WorkspaceName,
		LocalDir:      e.cfg.LocalDir,
		Paused:        e.cfg.Paused,
		IntervalSec:   e.cfg.IntervalSec,
		SyncedFiles:   e.synced,
		CloudOnly:     e.cloudOnly,
		Uploaded:      e.uploaded,
		Downloaded:    e.downloaded,
		Moved:         e.moved,
		Conflicts:     e.conflicts,
		LastSyncAt:    lastSync,
		LastError:     e.lastError,
		Current:       e.current,
		Watching:      e.watcher != nil,
		LoggedIn:      e.cfg.Token != "",
		AuthExpired:   e.cfg.Token != "" && e.authFailed,
		TokenStorage:  ts,
		Logs:          logsCopy,
	}
}

func (e *Engine) emitStatus() {
	e.mu.Lock()
	fn := e.onStatus
	e.mu.Unlock()
	if fn != nil {
		fn(e.Snapshot())
	}
}

func (e *Engine) setCurrent(s string) {
	e.mu.Lock()
	e.current = s
	e.mu.Unlock()
}

func (e *Engine) addLog(action, relPath, msg string) {
	e.mu.Lock()
	ev := SyncEvent{Time: time.Now().Format("15:04:05"), Action: action, Path: relPath, Message: msg}
	e.logs = append([]SyncEvent{ev}, e.logs...)
	if len(e.logs) > 100 {
		e.logs = e.logs[:100]
	}
	e.mu.Unlock()
}

func (e *Engine) loadState() {
	if e.statePath == "" {
		return
	}
	b, err := os.ReadFile(e.statePath)
	if err != nil {
		return
	}
	var st SyncState
	if json.Unmarshal(b, &st) == nil {
		if st.Files == nil {
			st.Files = map[string]SyncEntry{}
		}
		if st.Dirs == nil {
			st.Dirs = map[string]string{}
		}
		if st.Uploads == nil {
			st.Uploads = map[string]*PendingUpload{}
		}
		e.state = &st
	}
}

func (e *Engine) saveState() {
	if e.statePath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.statePath), 0o700)
	b, err := json.MarshalIndent(e.state, "", "  ")
	if err != nil {
		return
	}
	tmp := e.statePath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, e.statePath)
	}
}

func (e *Engine) recount() {
	n, c := 0, 0
	for _, f := range e.state.Files {
		if f.Placeholder {
			c++
		} else {
			n++
		}
	}
	e.mu.Lock()
	e.synced, e.cloudOnly = n, c
	e.mu.Unlock()
}

// ---------------------------------------------------------------------------
// scanning
// ---------------------------------------------------------------------------

type localFile struct {
	AbsPath     string
	Hash        string
	Size        int64
	MTimeNs     int64
	Placeholder bool
	NodeID      string // placeholder only
}

type localScan struct {
	files map[string]localFile
	dirs  map[string]bool
}

func scanLocal(root string, st *SyncState, skip func(string, bool) bool) (*localScan, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	out := &localScan{files: map[string]localFile{}, dirs: map[string]bool{}}
	stubs := map[string]localFile{}
	now := time.Now().UnixNano()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if skip(rel, true) {
				return filepath.SkipDir
			}
			out.dirs[rel] = true
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		if IsPlaceholderPath(rel) {
			real := strings.TrimSuffix(rel, PlaceholderSuffix)
			if skip(real, false) {
				return nil
			}
			ph, perr := readPlaceholder(p)
			if perr != nil {
				return nil
			}
			stubs[real] = localFile{AbsPath: p, Hash: ph.Hash, Size: ph.Size, Placeholder: true, NodeID: ph.NodeID}
			return nil
		}
		if skip(rel, false) {
			return nil
		}
		mt := info.ModTime().UnixNano()
		lf := localFile{AbsPath: p, Size: info.Size(), MTimeNs: mt}
		if prev, ok := st.Files[rel]; ok && !prev.Placeholder && prev.MTimeNs == mt && prev.Size == info.Size() && prev.Hash != "" && now-mt > int64(2*time.Second) {
			lf.Hash = prev.Hash // hash cache: unchanged size+mtime
		} else {
			h, sz, herr := HashFile(p)
			if herr != nil {
				return nil
			}
			lf.Hash, lf.Size = h, sz
		}
		out.files[rel] = lf
		return nil
	})
	for rel, s := range stubs {
		if _, real := out.files[rel]; !real {
			out.files[rel] = s
		} else {
			_ = os.Remove(s.AbsPath) // file was hydrated by hand; stub is stale
		}
	}
	return out, err
}

func walkRemote(c *Client, rootID string, skip func(string, bool) bool) (files map[string]RemoteNode, dirs map[string]string, err error) {
	files = map[string]RemoteNode{}
	dirs = map[string]string{"": rootID}
	var walk func(nodeID, prefix string, depth int) error
	walk = func(nodeID, prefix string, depth int) error {
		if depth > 64 {
			return nil
		}
		items, err := c.ListChildren(nodeID)
		if err != nil {
			return err
		}
		for _, it := range items {
			if it.Name == "" || strings.Contains(it.Name, "/") {
				continue
			}
			rel := it.Name
			if prefix != "" {
				rel = prefix + "/" + it.Name
			}
			switch it.Type {
			case "folder":
				if skip(rel, true) {
					continue
				}
				dirs[rel] = it.ID
				if err := walk(it.ID, rel, depth+1); err != nil {
					return err
				}
			case "file":
				if skip(rel, false) {
					continue
				}
				files[rel] = it
			}
		}
		return nil
	}
	err = walk(rootID, "", 0)
	return files, dirs, err
}

func ensureRemoteDir(c *Client, dirs map[string]string, relDir string) (string, error) {
	if relDir == "" || relDir == "." {
		return dirs[""], nil
	}
	if id, ok := dirs[relDir]; ok {
		return id, nil
	}
	parent := path.Dir(relDir)
	if parent == "." {
		parent = ""
	}
	parentID, err := ensureRemoteDir(c, dirs, parent)
	if err != nil {
		return "", err
	}
	id, err := c.Mkdir(parentID, path.Base(relDir))
	if err != nil {
		return "", err
	}
	dirs[relDir] = id
	return id, nil
}

// numberedName 在扩展名前插入序号（与服务端网页上传的"自动重命名"一致）：
// aaa.doc → aaa_1.doc；README → README_1；.env → .env_1。
func numberedName(name string, n int) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem, ext = name, ""
	}
	suffix := fmt.Sprintf("_%d", n)
	maxStem := 255 - len(suffix) - len(ext)
	if maxStem < 1 {
		return fmt.Sprintf("file%s", suffix)
	}
	if len(stem) > maxStem {
		cut := maxStem
		for cut > 0 && !utf8.RuneStart(stem[cut]) {
			cut--
		}
		stem = stem[:cut]
	}
	return stem + suffix + ext
}

// conflictRel 返回 rel 同目录下第一个可用的序号路径：本地、同步状态与云端快照中都不能已有该名字。
func (r *run) conflictRel(rel string, tried map[string]bool) string {
	dir, base := path.Dir(rel), path.Base(rel)
	for n := 1; n <= 999; n++ {
		cand := numberedName(base, n)
		if dir != "." && dir != "" {
			cand = dir + "/" + cand
		}
		if tried[cand] {
			continue
		}
		if _, ok := r.rfiles[cand]; ok {
			continue
		}
		if _, ok := r.st.Files[cand]; ok {
			continue
		}
		if _, err := os.Lstat(r.abs(cand)); err == nil {
			continue
		}
		return cand
	}
	return ""
}

func dirOf(rel string) string {
	d := path.Dir(rel)
	if d == "." {
		return ""
	}
	return d
}

// ---------------------------------------------------------------------------
// one synchronisation pass
// ---------------------------------------------------------------------------

type run struct {
	e      *Engine
	cfg    Config
	c      *Client
	loc    *localScan
	rfiles map[string]RemoteNode
	rdirs  map[string]string
	st     *SyncState
	skip   func(string, bool) bool
	up     int
	down   int
	moved  int
	conf   int
}

func (r *run) abs(rel string) string { return filepath.Join(r.cfg.LocalDir, filepath.FromSlash(rel)) }

func (r *run) placeholderEligible(rem RemoteNode) bool {
	return r.cfg.OnDemand && rem.Size >= int64(r.cfg.OnDemandMinMB)<<20
}

func statMTime(p string) int64 {
	if st, err := os.Stat(p); err == nil {
		return st.ModTime().UnixNano()
	}
	return time.Now().UnixNano()
}

func (r *run) download(rel string, rem RemoteNode, asNew bool) bool {
	abs := r.abs(rel)
	if !rem.DownloadAllowed() {
		// 禁止下载：不拉取内容，只放一个“网页端打开”的入口
		return r.webOnly(rel, rem, localFile{})
	}
	if asNew && r.placeholderEligible(rem) {
		if err := writePlaceholder(abs, placeholderFile{NodeID: rem.ID, Name: path.Base(rel), Hash: rem.ContentHash, Size: rem.Size}); err != nil {
			r.e.addLog("error", rel, "创建云端占位文件失败: "+err.Error())
			return false
		}
		r.st.Files[rel] = SyncEntry{NodeID: rem.ID, Hash: rem.ContentHash, Size: rem.Size, Placeholder: true}
		r.e.addLog("placeholder", rel, "云端文件（按需下载）")
		return true
	}
	r.e.setCurrent(rel)
	h, sz, err := r.c.DownloadFile(rem.ID, abs)
	r.e.setCurrent("")
	if err != nil {
		r.e.addLog("error", rel, "下载失败: "+err.Error())
		return false
	}
	_ = os.Remove(abs + PlaceholderSuffix)
	r.st.Files[rel] = SyncEntry{NodeID: rem.ID, Hash: h, Size: sz, MTimeNs: statMTime(abs)}
	r.down++
	r.e.addLog("download", rel, "已从云端下载")
	return true
}

// webOnly 用“仅网页端打开”的入口替换本地文件，并移除本地真实副本。调用方需保证副本无未同步修改。
func (r *run) webOnly(rel string, rem RemoteNode, loc localFile) bool {
	abs := r.abs(rel)
	if err := writePlaceholder(abs, placeholderFile{NodeID: rem.ID, Name: path.Base(rel), Hash: rem.ContentHash, Size: rem.Size, WebOnly: true}); err != nil {
		r.e.addLog("error", rel, "创建网页端入口失败: "+err.Error())
		return false
	}
	if !loc.Placeholder {
		_ = os.Remove(abs)
	}
	r.st.Files[rel] = SyncEntry{NodeID: rem.ID, Hash: rem.ContentHash, Size: rem.Size, Placeholder: true, WebOnly: true}
	r.e.addLog("placeholder", rel, "禁止下载：仅可在网页端打开，本地不保留副本")
	return true
}

// restrictLocal 处理“已有本地副本，但云端现在禁止下载”的情况。
// 本地副本与上次同步一致 → 直接移除；有未同步修改 → 先推送（需要编辑权限），失败则保留本地副本并报错。
func (r *run) restrictLocal(rel string, loc localFile, rem RemoteNode, prev SyncEntry, hasPrev bool) {
	if loc.Placeholder {
		if !hasPrev || !prev.WebOnly || prev.Hash != rem.ContentHash || prev.NodeID != rem.ID {
			r.webOnly(rel, rem, loc)
		}
		return
	}
	if loc.Hash != rem.ContentHash && !(hasPrev && prev.Hash == loc.Hash) {
		ent, ok := r.upload(rel, loc, "禁止下载文件的本地修改已推送至云端")
		if !ok {
			r.e.addLog("error", rel, "禁止下载的文件有未同步修改，已保留本地副本，请在网页端处理后再同步")
			return
		}
		// 入口记录的是刚上传后的版本，而不是同步开始时看到的远端版本
		rem.ID, rem.ContentHash, rem.Size = ent.NodeID, ent.Hash, ent.Size
	}
	r.webOnly(rel, rem, loc)
}

func (r *run) upload(rel string, lf localFile, msg string) (SyncEntry, bool) {
	parentID, err := ensureRemoteDir(r.c, r.rdirs, dirOf(rel))
	if err != nil {
		r.e.addLog("error", rel, "创建云端目录失败: "+err.Error())
		return SyncEntry{}, false
	}
	r.e.setCurrent(rel)
	defer r.e.setCurrent("")
	nodeID, h, err := r.c.UploadFile(parentID, path.Base(rel), lf.AbsPath, lf.Hash, true, r.st.Uploads[rel], func(p *PendingUpload) {
		if p == nil {
			delete(r.st.Uploads, rel)
		} else {
			r.st.Uploads[rel] = p
		}
		r.e.saveState()
	})
	if err != nil {
		r.e.addLog("error", rel, "上传失败: "+err.Error())
		return SyncEntry{}, false
	}
	if h == "" {
		h = lf.Hash
	}
	ent := SyncEntry{NodeID: nodeID, Hash: h, Size: lf.Size, MTimeNs: lf.MTimeNs}
	r.st.Files[rel] = ent
	r.up++
	r.e.addLog("upload", rel, msg)
	return ent, true
}

func (r *run) trashLocal(rel string, lf localFile) {
	dst := filepath.Join(r.cfg.LocalDir, ".fasteda-trash", filepath.FromSlash(rel))
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	if lf.Placeholder {
		_ = os.Remove(lf.AbsPath)
		delete(r.st.Files, rel)
		r.e.addLog("delete_local", rel, "云端已删除，移除占位文件")
		return
	}
	if err := os.Rename(lf.AbsPath, dst); err == nil {
		delete(r.st.Files, rel)
		r.e.addLog("delete_local", rel, "云端已删除，本地移入 .fasteda-trash")
	} else {
		r.e.addLog("error", rel, "移入本地回收目录失败: "+err.Error())
	}
}

// detectMoves turns delete+create pairs into real moves/renames so the cloud node (its version
// history, share links, comments) survives. Remote→local uses the stable node ID; local→remote
// matches an unchanged content hash.
func (r *run) detectMoves() {
	byID := map[string]string{}
	for rel, n := range r.rfiles {
		byID[n.ID] = rel
	}
	keys := make([]string, 0, len(r.st.Files))
	for k := range r.st.Files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	// remote moved/renamed -> mirror locally
	for _, rel := range keys {
		prev := r.st.Files[rel]
		if prev.NodeID == "" {
			continue
		}
		if _, still := r.rfiles[rel]; still {
			continue
		}
		newRel, ok := byID[prev.NodeID]
		if !ok || newRel == rel {
			continue
		}
		src, has := r.loc.files[rel]
		if !has {
			continue
		}
		if _, clash := r.loc.files[newRel]; clash {
			continue
		}
		if _, clash := r.st.Files[newRel]; clash {
			continue
		}
		dst := r.abs(newRel)
		if src.Placeholder {
			dst += PlaceholderSuffix
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			continue
		}
		if err := os.Rename(src.AbsPath, dst); err != nil {
			r.e.addLog("error", rel, "同步云端重命名/移动失败: "+err.Error())
			continue
		}
		src.AbsPath = dst
		delete(r.loc.files, rel)
		r.loc.files[newRel] = src
		delete(r.st.Files, rel)
		r.st.Files[newRel] = prev
		r.moved++
		r.e.addLog("move", newRel, "云端已移动/重命名，本地同步: "+rel+" → "+newRel)
	}

	// local moved/renamed -> mirror to cloud
	newByHash := map[string][]string{}
	for rel, lf := range r.loc.files {
		if lf.Placeholder || lf.Size == 0 {
			continue
		}
		if _, known := r.st.Files[rel]; known {
			continue
		}
		if _, onRemote := r.rfiles[rel]; onRemote {
			continue
		}
		newByHash[lf.Hash] = append(newByHash[lf.Hash], rel)
	}
	goneByHash := map[string][]string{}
	for _, rel := range keys {
		prev, ok := r.st.Files[rel]
		if !ok || prev.Placeholder || prev.Size == 0 {
			continue
		}
		if _, has := r.loc.files[rel]; has {
			continue
		}
		rn, onRemote := r.rfiles[rel]
		if !onRemote || rn.ID != prev.NodeID || rn.ContentHash != prev.Hash {
			continue
		}
		goneByHash[prev.Hash] = append(goneByHash[prev.Hash], rel)
	}
	for hash, olds := range goneByHash {
		news := newByHash[hash]
		if len(olds) != 1 || len(news) != 1 {
			continue // ambiguous (copies); fall back to delete + upload
		}
		oldRel, newRel := olds[0], news[0]
		node := r.rfiles[oldRel]
		cur := oldRel
		if dirOf(oldRel) != dirOf(newRel) {
			pid, err := ensureRemoteDir(r.c, r.rdirs, dirOf(newRel))
			if err != nil {
				continue
			}
			if err := r.c.MoveNode(node.ID, pid); err != nil {
				r.e.addLog("error", oldRel, "云端移动失败，将按删除+新增处理: "+err.Error())
				continue
			}
			cur = path.Join(dirOf(newRel), path.Base(oldRel))
		}
		if path.Base(cur) != path.Base(newRel) {
			if err := r.c.RenameNode(node.ID, path.Base(newRel)); err != nil {
				r.e.addLog("error", oldRel, "云端重命名失败: "+err.Error())
				// node already moved; keep bookkeeping consistent with where it really is
				ent := r.st.Files[oldRel]
				delete(r.st.Files, oldRel)
				delete(r.rfiles, oldRel)
				node.Name = path.Base(cur)
				r.rfiles[cur] = node
				r.st.Files[cur] = ent
				continue
			}
		}
		node.Name = path.Base(newRel)
		ent := r.st.Files[oldRel]
		ent.MTimeNs = r.loc.files[newRel].MTimeNs
		delete(r.st.Files, oldRel)
		delete(r.rfiles, oldRel)
		r.st.Files[newRel] = ent
		r.rfiles[newRel] = node
		r.moved++
		r.e.addLog("move", newRel, "本地已移动/重命名，云端同步（保留历史版本与分享）: "+oldRel+" → "+newRel)
	}
}

func (r *run) reconcileFile(rel string) {
	loc, hasLocal := r.loc.files[rel]
	rem, hasRemote := r.rfiles[rel]
	prev, hasPrev := r.st.Files[rel]

	switch {
	case hasLocal && !hasRemote:
		if loc.Placeholder || (hasPrev && prev.Hash == loc.Hash) {
			r.trashLocal(rel, loc)
			return
		}
		r.upload(rel, loc, "已上传至云端")

	case !hasLocal && hasRemote:
		if hasPrev && prev.Hash == rem.ContentHash {
			if err := r.c.TrashNode(rem.ID); err == nil {
				delete(r.st.Files, rel)
				r.e.addLog("delete_remote", rel, "本地已删除，云端移入回收站")
			} else {
				r.e.addLog("error", rel, "删除云端文件失败: "+err.Error())
			}
			return
		}
		r.download(rel, rem, true)

	case hasLocal && hasRemote:
		if !rem.DownloadAllowed() {
			r.restrictLocal(rel, loc, rem, prev, hasPrev)
			return
		}
		if loc.Placeholder {
			if !hasPrev || prev.Hash != rem.ContentHash || prev.NodeID != rem.ID || prev.WebOnly {
				_ = writePlaceholder(r.abs(rel), placeholderFile{NodeID: rem.ID, Name: path.Base(rel), Hash: rem.ContentHash, Size: rem.Size})
				r.st.Files[rel] = SyncEntry{NodeID: rem.ID, Hash: rem.ContentHash, Size: rem.Size, Placeholder: true}
			}
			return
		}
		if loc.Hash == rem.ContentHash {
			r.st.Files[rel] = SyncEntry{NodeID: rem.ID, Hash: loc.Hash, Size: loc.Size, MTimeNs: loc.MTimeNs}
			return
		}
		switch {
		case hasPrev && prev.Hash == rem.ContentHash && !prev.Placeholder:
			r.upload(rel, loc, "已推送新版本至云端")
		case hasPrev && prev.Hash == loc.Hash:
			r.download(rel, rem, false)
		case hasPrev && prev.Placeholder && prev.Hash == rem.ContentHash:
			r.upload(rel, loc, "已推送新版本至云端")
		default:
			r.conflict(rel, loc, rem)
		}

	default:
		delete(r.st.Files, rel)
	}
}

// conflict 处理双端都改过的文件：本地版本以同名序号名（aaa_1.doc）保存到云端并改名到本地，
// 云端原版本回写到 rel。与网页端"自动重命名"一致，不会覆盖任何已有文件。
func (r *run) conflict(rel string, loc localFile, rem RemoteNode) {
	parentID, err := ensureRemoteDir(r.c, r.rdirs, dirOf(rel))
	if err != nil {
		r.e.addLog("error", rel, "创建云端目录失败: "+err.Error())
		return
	}
	var cRel, nid, ch string
	tried := map[string]bool{}
	for attempt := 0; attempt < 5; attempt++ {
		cRel = r.conflictRel(rel, tried)
		if cRel == "" {
			break
		}
		// overwrite=false：服务端若发现同名（有人刚好抢先创建）返回 409，换下一个序号重试
		nid, ch, err = r.c.UploadFile(parentID, path.Base(cRel), loc.AbsPath, loc.Hash, false, nil, nil)
		if err == nil {
			break
		}
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == 409 {
			tried[cRel] = true
			err = nil
			cRel = ""
			continue
		}
		break
	}
	if cRel == "" || err != nil {
		msg := "找不到可用的同名序号"
		if err != nil {
			msg = err.Error()
		}
		r.e.addLog("error", rel, "保留同名副本失败，本地版本未改动: "+msg)
		return
	}
	// 云端副本已就位，再把本地文件改名为同一个名字；失败时不记录状态，下一轮会重新判定
	if err := os.Rename(loc.AbsPath, r.abs(cRel)); err != nil {
		r.e.addLog("error", rel, "本地版本已上传为 "+cRel+"，但本地改名失败: "+err.Error())
		return
	}
	delete(r.st.Files, rel)
	r.st.Files[cRel] = SyncEntry{NodeID: nid, Hash: ch, Size: loc.Size, MTimeNs: statMTime(r.abs(cRel))}
	if r.download(rel, rem, false) {
		r.down--
	}
	r.conf++
	r.e.addLog("conflict", rel, "检测到双端冲突：本地版本已保存为 "+cRel+"，云端版本保留在 "+rel)
}

func (r *run) uploadAs(rel, abs string) (string, string, error) {
	parentID, err := ensureRemoteDir(r.c, r.rdirs, dirOf(rel))
	if err != nil {
		return "", "", err
	}
	return r.c.UploadFile(parentID, path.Base(rel), abs, "", true, nil, nil)
}

// reconcileDirs mirrors folders (including empty ones) and cleans up folders that vanished on one side.
func (r *run) reconcileDirs() {
	rd := make([]string, 0, len(r.rdirs))
	for rel := range r.rdirs {
		if rel != "" {
			rd = append(rd, rel)
		}
	}
	sort.Slice(rd, func(i, j int) bool {
		return strings.Count(rd[i], "/") < strings.Count(rd[j], "/") || (strings.Count(rd[i], "/") == strings.Count(rd[j], "/") && rd[i] < rd[j])
	})
	seen := map[string]bool{}
	var gone []string // remote folders whose local copy was deleted
	for _, rel := range rd {
		seen[rel] = true
		id := r.rdirs[rel]
		if st, err := os.Stat(r.abs(rel)); err == nil && st.IsDir() {
			r.st.Dirs[rel] = id
			continue
		}
		if _, was := r.st.Dirs[rel]; was {
			gone = append(gone, rel)
			continue
		}
		if err := os.MkdirAll(r.abs(rel), 0o755); err == nil {
			r.st.Dirs[rel] = id
		}
	}
	// deepest first so parents become empty
	sort.Slice(gone, func(i, j int) bool { return strings.Count(gone[i], "/") > strings.Count(gone[j], "/") })
	for _, rel := range gone {
		kids, err := r.c.ListChildren(r.rdirs[rel])
		if err != nil || len(kids) > 0 {
			continue // someone put something there remotely; keep it (it will be re-downloaded)
		}
		if err := r.c.TrashNode(r.rdirs[rel]); err == nil {
			delete(r.st.Dirs, rel)
			r.e.addLog("delete_remote", rel, "本地文件夹已删除，云端文件夹移入回收站")
		}
	}
	// local folders: new ones are created remotely, remote-deleted ones are removed when empty
	ld := make([]string, 0, len(r.loc.dirs))
	for rel := range r.loc.dirs {
		ld = append(ld, rel)
	}
	sort.Slice(ld, func(i, j int) bool { return strings.Count(ld[i], "/") > strings.Count(ld[j], "/") })
	for _, rel := range ld {
		if seen[rel] {
			continue
		}
		if _, was := r.st.Dirs[rel]; was {
			if err := os.Remove(r.abs(rel)); err == nil {
				delete(r.st.Dirs, rel)
			}
			continue
		}
		if id, err := ensureRemoteDir(r.c, r.rdirs, rel); err == nil {
			r.st.Dirs[rel] = id
		}
	}
	for rel := range r.st.Dirs {
		if _, ok := r.rdirs[rel]; !ok {
			if _, err := os.Stat(r.abs(rel)); err != nil {
				delete(r.st.Dirs, rel)
			}
		}
	}
}

// applySelectiveSync removes local copies of folders the user excluded (never touching the cloud).
func (r *run) applySelectiveSync() {
	if len(r.cfg.ExcludedPaths) == 0 {
		return
	}
	for rel, ent := range r.st.Files {
		if !pathExcluded(rel, r.cfg.ExcludedPaths) {
			continue
		}
		abs := r.abs(rel)
		if ent.Placeholder {
			_ = os.Remove(abs + PlaceholderSuffix)
		} else if h, _, err := HashFile(abs); err == nil && h == ent.Hash {
			_ = os.Remove(abs)
		} else if err == nil {
			r.e.addLog("info", rel, "已取消同步，但本地有未同步修改，保留本地文件")
		}
		delete(r.st.Files, rel)
	}
	for rel := range r.st.Dirs {
		if pathExcluded(rel, r.cfg.ExcludedPaths) {
			_ = os.Remove(r.abs(rel)) // only succeeds when empty
			delete(r.st.Dirs, rel)
		}
	}
	// prune empty leftover directories bottom-up
	for _, ex := range r.cfg.ExcludedPaths {
		ex = strings.Trim(ex, "/")
		if ex == "" {
			continue
		}
		var dirs []string
		_ = filepath.WalkDir(r.abs(ex), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				dirs = append(dirs, p)
			}
			return nil
		})
		for i := len(dirs) - 1; i >= 0; i-- {
			_ = os.Remove(dirs[i])
		}
	}
}

// SyncOnce runs one complete bidirectional synchronisation pass.
func (e *Engine) SyncOnce() error {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()

	cfg := e.Config()
	if cfg.Token == "" || cfg.RootID == "" || cfg.ServerURL == "" {
		e.mu.Lock()
		e.status = "unconfigured"
		e.mu.Unlock()
		e.emitStatus()
		return errors.New("sync not configured")
	}

	e.mu.Lock()
	e.status = "syncing"
	e.lastError = ""
	e.authFailed = false
	e.mu.Unlock()
	e.emitStatus()
	e.refreshIgnorer()

	client := e.newClient(cfg)
	if cfg.WorkspaceID != "" {
		if s, err := client.Stamp(cfg.WorkspaceID); err == nil {
			e.mu.Lock()
			e.lastStamp = s
			e.mu.Unlock()
		}
	}
	skip := e.skipFn()
	locals, err := scanLocal(cfg.LocalDir, e.state, skip)
	if err != nil {
		return e.failSync("scan local failed: " + err.Error())
	}
	rfiles, rdirs, err := walkRemote(client, cfg.RootID, skip)
	if err != nil {
		return e.failSyncErr("list remote failed: ", err)
	}
	r := &run{e: e, cfg: cfg, c: client, loc: locals, rfiles: rfiles, rdirs: rdirs, st: e.state, skip: skip}

	r.applySelectiveSync()
	r.detectMoves()

	set := map[string]struct{}{}
	for p := range r.loc.files {
		set[p] = struct{}{}
	}
	for p := range r.rfiles {
		set[p] = struct{}{}
	}
	for p := range r.st.Files {
		if !skip(p, false) {
			set[p] = struct{}{}
		}
	}
	all := make([]string, 0, len(set))
	for p := range set {
		all = append(all, p)
	}
	sort.Strings(all)
	for _, rel := range all {
		select {
		case <-e.stopCh:
			e.saveState()
			return nil
		default:
		}
		r.reconcileFile(rel)
	}
	r.reconcileDirs()
	e.saveState()
	e.recount()

	e.mu.Lock()
	e.uploaded += r.up
	e.downloaded += r.down
	e.moved += r.moved
	e.conflicts += r.conf
	e.lastSyncAt = time.Now()
	e.current = ""
	if e.cfg.Paused {
		e.status = "paused"
	} else {
		e.status = "idle"
	}
	e.mu.Unlock()
	e.emitStatus()

	if cfg.Notify && (r.up > 0 || r.down > 0 || r.conf > 0 || r.moved > 0) {
		msg := fmt.Sprintf("上传 %d · 下载 %d", r.up, r.down)
		if r.moved > 0 {
			msg += fmt.Sprintf(" · 移动 %d", r.moved)
		}
		if r.conf > 0 {
			msg += fmt.Sprintf(" · 冲突副本 %d", r.conf)
		}
		desktopNotify("Fasteda Drive 同步完成", msg)
	}
	return nil
}

// failSyncErr records a failure; 401/403 from the server marks the login as expired.
func (e *Engine) failSyncErr(prefix string, err error) error {
	var ae *APIError
	if errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403) {
		e.mu.Lock()
		e.authFailed = true
		e.mu.Unlock()
		return e.failSync("登录已失效（" + ae.Error() + "），请重新登录")
	}
	return e.failSync(prefix + err.Error())
}

func (e *Engine) failSync(msg string) error {
	e.mu.Lock()
	e.status = "error"
	e.lastError = msg
	e.current = ""
	e.mu.Unlock()
	e.addLog("error", "", msg)
	e.emitStatus()
	return errors.New(msg)
}

// ---------------------------------------------------------------------------
// on-demand files
// ---------------------------------------------------------------------------

func (e *Engine) safeRel(rel string) (string, error) {
	rel = strings.TrimSuffix(filepath.ToSlash(rel), PlaceholderSuffix)
	rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
	if rel == "" {
		return "", errors.New("empty path")
	}
	return rel, nil
}

// RelFromLocal converts an absolute local path (real file or stub) into a sync-relative path.
func (e *Engine) RelFromLocal(p string) (string, error) {
	cfg := e.Config()
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(cfg.LocalDir, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", errors.New("path is outside the Fasteda folder")
	}
	return e.safeRel(rel)
}

// Hydrate downloads a cloud-only placeholder (or file) and returns the real local path.
func (e *Engine) Hydrate(rel string) (string, error) {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	rel, err := e.safeRel(rel)
	if err != nil {
		return "", err
	}
	cfg := e.Config()
	abs := filepath.Join(cfg.LocalDir, filepath.FromSlash(rel))
	if ph, perr := readPlaceholder(abs + PlaceholderSuffix); perr == nil && ph.WebOnly {
		return "", ErrWebOnly
	}
	ent, ok := e.state.Files[rel]
	if ok && ent.WebOnly {
		return "", ErrWebOnly
	}
	if !ok {
		if ph, perr := readPlaceholder(abs + PlaceholderSuffix); perr == nil {
			ent = SyncEntry{NodeID: ph.NodeID, Hash: ph.Hash, Size: ph.Size, Placeholder: true}
		} else if _, serr := os.Stat(abs); serr == nil {
			return abs, nil
		} else {
			return "", errors.New("not a synced file")
		}
	}
	if !ent.Placeholder {
		return abs, nil
	}
	e.mu.Lock()
	e.status = "syncing"
	e.current = rel
	e.mu.Unlock()
	e.emitStatus()
	h, sz, derr := e.newClient(cfg).DownloadFile(ent.NodeID, abs)
	e.mu.Lock()
	e.current = ""
	e.status = "idle"
	e.mu.Unlock()
	if derr != nil {
		e.addLog("error", rel, "按需下载失败: "+derr.Error())
		e.emitStatus()
		return "", derr
	}
	_ = os.Remove(abs + PlaceholderSuffix)
	e.state.Files[rel] = SyncEntry{NodeID: ent.NodeID, Hash: h, Size: sz, MTimeNs: statMTime(abs)}
	e.saveState()
	e.recount()
	e.mu.Lock()
	e.downloaded++
	e.mu.Unlock()
	e.addLog("download", rel, "按需下载完成")
	e.emitStatus()
	return abs, nil
}

func safeBaseName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return ""
	}
	return name
}

// OpenLocalByNode downloads the file when needed and opens it in the local office suite.
// WPS is preferred, then Microsoft Office, then LibreOffice. A file that cannot be
// downloaded returns ErrWebOnly. A copy already in the sync folder is opened in place
// so later saves keep syncing.
func (e *Engine) OpenLocalByNode(nodeID, name, relHint string) (string, error) {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return "", errors.New("缺少文件")
	}
	e.syncMu.Lock()
	var rel string
	var ent SyncEntry
	var found bool
	for p, f := range e.state.Files {
		if f.NodeID == nodeID {
			rel, ent, found = p, f, true
			break
		}
	}
	e.syncMu.Unlock()
	if found && ent.WebOnly {
		return "", ErrWebOnly
	}
	var abs string
	if found {
		var err error
		abs, err = e.Hydrate(rel)
		if err != nil {
			return "", err
		}
	} else if strings.TrimSpace(relHint) != "" {
		if hint, err := e.safeRel(relHint); err == nil {
			cand := filepath.Join(e.Config().LocalDir, filepath.FromSlash(hint))
			if ph, perr := readPlaceholder(cand + PlaceholderSuffix); perr == nil && ph.NodeID == nodeID {
				if ph.WebOnly {
					return "", ErrWebOnly
				}
				abs, err = e.Hydrate(hint)
				if err != nil {
					return "", err
				}
			}
		}
	}
	if abs == "" {
		cfg := e.Config()
		if cfg.Token == "" || cfg.ServerURL == "" {
			return "", errors.New("同步客户端未登录")
		}
		base := safeBaseName(name)
		if base == "" {
			base = nodeID
		}
		abs = filepath.Join(cfg.LocalDir, ".fasteda-open", nodeID, base)
		if _, _, err := e.newClient(cfg).DownloadFile(nodeID, abs); err != nil {
			var ae *APIError
			if errors.As(err, &ae) && ae.Status == 403 {
				return "", ErrWebOnly
			}
			return "", err
		}
	}
	app, err := OpenInLocalEditor(abs)
	if err != nil {
		return "", err
	}
	e.addLog("info", name, "已用"+app+"打开")
	return app, nil
}

// OpenOnline 返回该文件在网页端编辑器中的完整地址。不下载任何内容；不支持在线编辑的类型返回错误。
func (e *Engine) OpenOnline(rel string) (string, error) {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	rel, err := e.safeRel(rel)
	if err != nil {
		return "", err
	}
	cfg := e.Config()
	abs := filepath.Join(cfg.LocalDir, filepath.FromSlash(rel))
	nodeID := ""
	if ent, ok := e.state.Files[rel]; ok {
		nodeID = ent.NodeID
	}
	if ph, perr := readPlaceholder(abs + PlaceholderSuffix); perr == nil {
		nodeID = ph.NodeID
	}
	if nodeID == "" {
		return "", errors.New("not a synced file")
	}
	s, err := e.newClient(cfg).OpenOfficeSession(nodeID)
	if err != nil {
		return "", err
	}
	if !s.OpensOnline() {
		msg := s.Message
		if msg == "" {
			msg = "此类型不支持在线编辑，请在网页端预览"
		}
		return "", errors.New(msg)
	}
	e.addLog("info", rel, "已在网页端打开")
	return strings.TrimRight(cfg.ServerURL, "/") + s.EditorURL, nil
}

// Free turns a fully synced local file back into a cloud-only placeholder to reclaim disk space.
func (e *Engine) Free(rel string) error {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	rel, err := e.safeRel(rel)
	if err != nil {
		return err
	}
	cfg := e.Config()
	abs := filepath.Join(cfg.LocalDir, filepath.FromSlash(rel))
	ent, ok := e.state.Files[rel]
	if ok && ent.WebOnly {
		return ErrWebOnly
	}
	if !ok || ent.Placeholder {
		return errors.New("file is not a synced local copy")
	}
	h, _, herr := HashFile(abs)
	if herr != nil {
		return herr
	}
	if h != ent.Hash {
		return errors.New("本地文件有未同步的修改，请先同步后再释放空间")
	}
	if err := writePlaceholder(abs, placeholderFile{NodeID: ent.NodeID, Name: path.Base(rel), Hash: ent.Hash, Size: ent.Size}); err != nil {
		return err
	}
	if err := os.Remove(abs); err != nil {
		_ = os.Remove(abs + PlaceholderSuffix)
		return err
	}
	ent.Placeholder = true
	ent.MTimeNs = 0
	e.state.Files[rel] = ent
	e.saveState()
	e.recount()
	e.addLog("placeholder", rel, "已释放本地空间（仍在云端）")
	e.emitStatus()
	return nil
}

// ListPlaceholders returns cloud-only files (relative paths) and their sizes.
func (e *Engine) ListPlaceholders() map[string]int64 {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	out := map[string]int64{}
	for rel, ent := range e.state.Files {
		if ent.Placeholder {
			out[rel] = ent.Size
		}
	}
	return out
}

// ApplyIdentity applies a config change that may switch account/workspace. When the identity
// changed, the sync state is reset; if the sync folder is reused, its previous content is moved to
// "<dir>.prev-<timestamp>" first so nothing from the old account is ever uploaded to the new one.
func (e *Engine) ApplyIdentity(fn func(*Config), identityChanged bool) (backup string, err error) {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	if identityChanged && (len(e.state.Files) > 0 || len(e.state.Dirs) > 0) {
		cur := e.Config()
		next := cur
		fn(&next)
		if next.LocalDir == cur.LocalDir {
			if ents, rerr := os.ReadDir(cur.LocalDir); rerr == nil && len(ents) > 0 {
				backup = strings.TrimRight(cur.LocalDir, string(filepath.Separator)) + ".prev-" + time.Now().Format("20060102-150405")
				if err = os.Rename(cur.LocalDir, backup); err != nil {
					return "", err
				}
			}
		}
		e.state = newState()
		e.saveState()
		e.recount()
		e.mu.Lock()
		e.lastStamp = ""
		e.mu.Unlock()
	}
	return backup, e.UpdateConfig(fn)
}
