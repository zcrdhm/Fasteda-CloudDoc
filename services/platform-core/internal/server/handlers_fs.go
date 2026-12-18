package server

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/filetype"
	"github.com/fasteda/drive/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func chiURLParam(r *http.Request, key string) string { return chi.URLParam(r, key) }

func (a *App) handleListChildren(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	parentID := chiURLParam(r, "id")
	share := a.shareCtx(c)
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, parentID, share)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	q := r.URL.Query().Get("q")
	typFilter := r.URL.Query().Get("type") // file|folder|""
	sortBy := r.URL.Query().Get("sort")    // name|mtime|size
	orderBy := "type DESC, name COLLATE NOCASE"
	switch sortBy {
	case "mtime":
		orderBy = "type DESC, updated_at DESC"
	case "size":
		orderBy = "type DESC, size DESC, name COLLATE NOCASE"
	case "name":
		orderBy = "type DESC, name COLLATE NOCASE"
	}
	typeClause := ""
	if typFilter == "file" || typFilter == "folder" {
		typeClause = " AND type='" + typFilter + "'"
	}
	var rows *sql.Rows
	if q != "" {
		rows, err = a.Store.DB.Query(`SELECT id,name,type,size,content_hash,updated_at,current_revision_id FROM nodes
			WHERE tenant_id=? AND workspace_id=(SELECT workspace_id FROM nodes WHERE id=?) AND status='active' AND name LIKE ?`+typeClause+` ORDER BY `+orderBy,
			c.TenantID, parentID, "%"+q+"%")
	} else {
		rows, err = a.Store.DB.Query(`SELECT id,name,type,size,content_hash,updated_at,current_revision_id FROM nodes
			WHERE tenant_id=? AND parent_id=? AND status='active'`+typeClause+` ORDER BY `+orderBy, c.TenantID, parentID)
	}
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer rows.Close()
	type rowItem struct {
		id, name, typ string
		size          int64
		hash, updated sql.NullString
		rev           sql.NullString
	}
	var scanned []rowItem
	for rows.Next() {
		var it rowItem
		_ = rows.Scan(&it.id, &it.name, &it.typ, &it.size, &it.hash, &it.updated, &it.rev)
		scanned = append(scanned, it)
	}
	rows.Close()
	var out []map[string]any
	for _, it := range scanned {
		if q != "" {
			if it.id == parentID || !a.isDescendantInTenant(c.TenantID, parentID, it.id) {
				continue
			}
		}
		itemPerm, itemDL, perr := a.effectivePerm(c.TenantID, c.UserID, it.id, share)
		if perr != nil || !itemPerm.Allows(PermView) {
			continue
		}
		kind := string(filetype.KindFolder)
		if it.typ != "folder" {
			kind = string(filetype.KindOf(it.name))
		}
		out = append(out, map[string]any{
			"id": it.id, "name": it.name, "type": it.typ, "size": it.size, "kind": kind,
			"mime": filetype.MimeOf(it.name), "can_builtin_edit": filetype.CanBuiltinEdit(it.name),
			"needs_document_server": filetype.NeedsDocumentServer(it.name),
			"content_hash":          it.hash.String, "updated_at": it.updated.String, "revision_id": it.rev.String,
			"favorited": a.isFavorited(c.UserID, it.id),
			// 同步客户端据此决定：禁止下载的文件不落到本地，只保留「网页端打开」的入口
			"allow_download": itemDL, "can_edit": itemPerm.Allows(PermEdit),
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": out})
}

func isValidNodeName(name string) bool {
	s := strings.TrimSpace(name)
	if s == "" || s == "." || s == ".." || len(s) > 255 {
		return false
	}
	if strings.ContainsAny(s, "/\\\x00") {
		return false
	}
	return true
}

func (a *App) reclaimExpiredUploads(wsID string) {
	now := store.Now()
	var rows *sql.Rows
	var err error
	if wsID != "" {
		rows, err = a.Store.DB.Query(`SELECT id,workspace_id,reserved_quota FROM upload_sessions WHERE workspace_id=? AND status IN ('open','uploaded') AND expires_at <= ?`, wsID, now)
	} else {
		rows, err = a.Store.DB.Query(`SELECT id,workspace_id,reserved_quota FROM upload_sessions WHERE status IN ('open','uploaded') AND expires_at <= ?`, now)
	}
	if err != nil {
		return
	}
	type expItem struct {
		id, wsID string
		reserved int64
	}
	var list []expItem
	for rows.Next() {
		var x expItem
		_ = rows.Scan(&x.id, &x.wsID, &x.reserved)
		list = append(list, x)
	}
	rows.Close()
	for _, x := range list {
		tx, err := a.Store.DB.Begin()
		if err != nil {
			continue
		}
		res, err := tx.Exec(`UPDATE upload_sessions SET status='expired' WHERE id=? AND status IN ('open','uploaded')`, x.id)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 && x.reserved > 0 {
				_, _ = tx.Exec(`UPDATE quotas SET reserved_bytes=CASE WHEN reserved_bytes>=? THEN reserved_bytes-? ELSE 0 END WHERE workspace_id=?`, x.reserved, x.reserved, x.wsID)
			}
			_ = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		_ = os.Remove(filepath.Join(a.Cfg.DataDir, "uploads_"+x.id+".tok"))
		_ = os.Remove(a.partPath(x.id))
	}
}

func (a *App) handleMkdir(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	parentID := chiURLParam(r, "id")
	var req struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil || !isValidNodeName(req.Name) {
		writeErr(w, 400, "invalid name")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, parentID, nil)
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	var wsID string
	_ = a.Store.DB.QueryRow(`SELECT workspace_id FROM nodes WHERE id=?`, parentID).Scan(&wsID)
	id := uuid.NewString()
	now := store.Now()
	_, err = a.Store.DB.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, c.TenantID, wsID, parentID, req.Name, "folder", "active", 0, 1, c.UserID, c.UserID, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeErr(w, 409, "name conflict")
			return
		}
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "name": req.Name, "type": "folder"})
}

func (a *App) handleInitUpload(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	parentID := chiURLParam(r, "id")
	var req struct {
		Filename    string `json:"filename"`
		Size        int64  `json:"size"`
		ContentHash string `json:"content_hash"`
		Overwrite   bool   `json:"overwrite"`
		// conflict: ""(拒绝) | "overwrite"(新版本覆盖) | "rename"(自动重命名)；overwrite:true 等同 "overwrite"
		Conflict string `json:"conflict"`
	}
	if err := readJSON(r, &req); err != nil || !isValidNodeName(req.Filename) || req.Size < 0 {
		writeErr(w, 400, "invalid")
		return
	}
	conflict, ok := parseConflictMode(req.Conflict, req.Overwrite)
	if !ok {
		writeErr(w, 400, "invalid conflict")
		return
	}
	if req.ContentHash != "" && !store.IsValidBlobHash(req.ContentHash) {
		writeErr(w, 400, "invalid content_hash")
		return
	}
	req.Filename = strings.TrimSpace(req.Filename)
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, parentID, nil)
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	var wsID string
	_ = a.Store.DB.QueryRow(`SELECT workspace_id FROM nodes WHERE id=?`, parentID).Scan(&wsID)
	a.reclaimExpiredUploads(wsID)
	var existingID, existingType string
	errExist := a.Store.DB.QueryRow(`SELECT id,type FROM nodes WHERE parent_id=? AND name=? AND status='active'`, parentID, req.Filename).Scan(&existingID, &existingType)
	if errExist == nil {
		switch {
		case conflict == conflictOverwrite && existingType == "file":
			// 覆盖需要对原文件有编辑权限（父目录有权限不代表原文件可改，例如原文件单独设为只读）
			if eperm, _, err := a.effectivePerm(c.TenantID, c.UserID, existingID, nil); err != nil || !eperm.Allows(PermEdit) {
				writeErr(w, 403, "no permission to overwrite")
				return
			}
		case conflict == conflictRename:
			// 自动重命名在提交时选名（见 handleCompleteUpload），避免并发时选到同一个名字
		default:
			suggest, _ := freeNodeName(a.Store.DB, parentID, req.Filename)
			writeJSON(w, 409, map[string]any{
				"error":          "name conflict",
				"code":           "name_conflict",
				"existing_id":    existingID,
				"existing_type":  existingType,
				"suggested_name": suggest,
			})
			return
		}
	}
	uploadID := uuid.NewString()
	token, err := authutil.RandomToken(16)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	tokPath := filepath.Join(a.Cfg.DataDir, "uploads_"+uploadID+".tok")
	if err := os.WriteFile(tokPath, []byte(token), 0o600); err != nil {
		writeErr(w, 500, "storage error")
		return
	}
	tx, err := a.Store.DB.Begin()
	if err != nil {
		_ = os.Remove(tokPath)
		writeErr(w, 500, "internal error")
		return
	}
	defer tx.Rollback()
	var limit, used, reserved int64
	if err := tx.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=?`, wsID).Scan(&limit, &used, &reserved); err != nil {
		_ = os.Remove(tokPath)
		writeErr(w, 500, "quota missing")
		return
	}
	if used+reserved+req.Size > limit {
		_ = os.Remove(tokPath)
		writeErr(w, 403, "quota exceeded")
		return
	}
	exp := time.Now().UTC().Add(time.Duration(a.Cfg.BlobUploadTokenTTL) * time.Second).Format(time.RFC3339Nano)
	_, err = tx.Exec(`INSERT INTO upload_sessions(id,tenant_id,user_id,parent_id,workspace_id,filename,size,content_hash,reserved_quota,status,expires_at,created_at,conflict)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, uploadID, c.TenantID, c.UserID, parentID, wsID, req.Filename, req.Size, req.ContentHash, req.Size, "open", exp, store.Now(), conflict)
	if err != nil {
		_ = os.Remove(tokPath)
		writeErr(w, 500, "internal error")
		return
	}
	_, err = tx.Exec(`UPDATE quotas SET reserved_bytes=reserved_bytes+? WHERE workspace_id=?`, req.Size, wsID)
	if err != nil {
		_ = os.Remove(tokPath)
		writeErr(w, 500, "internal error")
		return
	}
	if err := tx.Commit(); err != nil {
		_ = os.Remove(tokPath)
		writeErr(w, 500, "internal error")
		return
	}
	base := a.Cfg.PublicURL + "/api/v1/uploads/" + uploadID
	writeJSON(w, 200, map[string]any{
		"upload_id":    uploadID,
		"upload_url":   base + "/blob?token=" + token,
		"chunk_url":    base + "/chunk?token=" + token,
		"status_url":   base + "/status?token=" + token,
		"upload_token": token,
		"max_chunk":    maxUploadChunk,
	})
}

// maxUploadChunk bounds one resumable PATCH body (the client uses smaller chunks).
const maxUploadChunk = 64 << 20

// uploadAuth validates the per-session upload token and returns the open session.
func (a *App) uploadAuth(w http.ResponseWriter, r *http.Request) (uploadID string, size int64, hash string, ok bool) {
	uploadID = chiURLParam(r, "uploadID")
	tok := r.URL.Query().Get("token")
	b, err := os.ReadFile(filepath.Join(a.Cfg.DataDir, "uploads_"+uploadID+".tok"))
	if err != nil || tok == "" || string(b) != tok {
		writeErr(w, 403, "bad token")
		return "", 0, "", false
	}
	var h sql.NullString
	var exp, wsID string
	err = a.Store.DB.QueryRow(`SELECT size,content_hash,expires_at,workspace_id FROM upload_sessions WHERE id=? AND status='open'`, uploadID).Scan(&size, &h, &exp, &wsID)
	if err != nil {
		writeErr(w, 404, "upload not found")
		return "", 0, "", false
	}
	if isSessionExpired(exp) {
		a.reclaimExpiredUploads(wsID)
		writeErr(w, 403, "upload expired")
		return "", 0, "", false
	}
	return uploadID, size, h.String, true
}

// commitBlobFile moves a fully written, verified temp file into content-addressed storage.
// The blob is written to the storage location of the workspace the upload belongs to.
func (a *App) commitBlobFile(tmpPath, sum, uploadID string) error {
	var wsID string
	_ = a.Store.DB.QueryRow(`SELECT workspace_id FROM upload_sessions WHERE id=?`, uploadID).Scan(&wsID)
	return a.Store.PublishBlobFile(a.Store.WorkspaceStorage(wsID), tmpPath, sum)
}

func (a *App) handlePutBlob(w http.ResponseWriter, r *http.Request) {
	uploadID, size, declared, ok := a.uploadAuth(w, r)
	if !ok {
		return
	}
	tmp, err := os.CreateTemp(a.Cfg.DataDir, "blobtmp_*")
	if err != nil {
		writeErr(w, 500, "storage error")
		return
	}
	tmpPath := tmp.Name()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r.Body, size+1))
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		writeErr(w, 400, "read failed")
		return
	}
	if n != size {
		_ = os.Remove(tmpPath)
		writeErr(w, 400, "size mismatch")
		return
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if declared != "" && declared != sum {
		_ = os.Remove(tmpPath)
		writeErr(w, 400, "hash mismatch")
		return
	}
	if err := a.commitBlobFile(tmpPath, sum, uploadID); err != nil {
		writeErr(w, 500, "storage error")
		return
	}
	_, _ = a.Store.DB.Exec(`UPDATE upload_sessions SET content_hash=?, status='uploaded' WHERE id=?`, sum, uploadID)
	writeJSON(w, 200, map[string]any{"content_hash": sum, "size": size})
}

func (a *App) partPath(uploadID string) string {
	return filepath.Join(a.Cfg.DataDir, "uploads_"+uploadID+".part")
}

// handleUploadStatus reports how many bytes of a resumable upload the server already holds.
func (a *App) handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	uploadID, size, _, ok := a.uploadAuth(w, r)
	if !ok {
		return
	}
	var cur int64
	if st, err := os.Stat(a.partPath(uploadID)); err == nil {
		cur = st.Size()
	}
	writeJSON(w, 200, map[string]any{"offset": cur, "size": size})
}

// handleUploadChunk appends one chunk at a given offset (resumable, memory-bounded upload).
func (a *App) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	uploadID, size, declared, ok := a.uploadAuth(w, r)
	if !ok {
		return
	}
	var offset int64
	if _, err := fmt.Sscanf(r.URL.Query().Get("offset"), "%d", &offset); err != nil || offset < 0 {
		writeErr(w, 400, "bad offset")
		return
	}
	part := a.partPath(uploadID)
	var cur int64
	if st, err := os.Stat(part); err == nil {
		cur = st.Size()
	}
	if offset != cur {
		writeJSON(w, 409, map[string]any{"error": "offset mismatch", "offset": cur})
		return
	}
	remaining := size - cur
	if remaining <= 0 {
		writeErr(w, 400, "already complete")
		return
	}
	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		writeErr(w, 500, "storage error")
		return
	}
	limit := int64(maxUploadChunk)
	if remaining < limit {
		limit = remaining
	}
	n, err := io.Copy(f, io.LimitReader(r.Body, limit+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil || n > limit {
		// roll back this partial write so the client can retry from the same offset
		_ = os.Truncate(part, cur)
		writeErr(w, 400, "bad chunk")
		return
	}
	newOff := cur + n
	if newOff < size {
		writeJSON(w, 200, map[string]any{"offset": newOff, "done": false})
		return
	}
	// last chunk: verify and publish
	pf, err := os.Open(part)
	if err != nil {
		writeErr(w, 500, "storage error")
		return
	}
	h := sha256.New()
	_, err = io.Copy(h, pf)
	pf.Close()
	if err != nil {
		writeErr(w, 500, "storage error")
		return
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if declared != "" && declared != sum {
		_ = os.Remove(part)
		writeErr(w, 400, "hash mismatch")
		return
	}
	if err := a.commitBlobFile(part, sum, uploadID); err != nil {
		writeErr(w, 500, "storage error")
		return
	}
	_, _ = a.Store.DB.Exec(`UPDATE upload_sessions SET content_hash=?, status='uploaded' WHERE id=?`, sum, uploadID)
	writeJSON(w, 200, map[string]any{"offset": newOff, "done": true, "content_hash": sum, "size": size})
}

// handleWorkspaceStamp returns a cheap change fingerprint so sync clients only crawl the tree when needed.
func (a *App) handleWorkspaceStamp(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := chiURLParam(r, "wsID")
	var n int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, c.UserID).Scan(&n); err != nil || n == 0 {
		writeErr(w, 403, "forbidden")
		return
	}
	var maxUpd sql.NullString
	var total, active int
	_ = a.Store.DB.QueryRow(`SELECT MAX(updated_at), COUNT(1), COALESCE(SUM(CASE WHEN status='active' THEN 1 ELSE 0 END),0) FROM nodes WHERE tenant_id=? AND workspace_id=?`,
		c.TenantID, wsID).Scan(&maxUpd, &total, &active)
	writeJSON(w, 200, map[string]any{"stamp": fmt.Sprintf("%s|%d|%d", maxUpd.String, total, active)})
}

func (a *App) handleCompleteUpload(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	uploadID := chiURLParam(r, "uploadID")
	var parentID, wsID, filename, status, contentHash, exp, conflict string
	var size, reserved int64
	err := a.Store.DB.QueryRow(`SELECT parent_id,workspace_id,filename,size,reserved_quota,status,content_hash,expires_at,conflict FROM upload_sessions WHERE id=? AND user_id=?`,
		uploadID, c.UserID).Scan(&parentID, &wsID, &filename, &size, &reserved, &status, &contentHash, &exp, &conflict)
	if err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if isSessionExpired(exp) {
		a.reclaimExpiredUploads(wsID)
		writeErr(w, 400, "upload expired")
		return
	}
	if status != "uploaded" && status != "open" {
		writeErr(w, 400, "bad status")
		return
	}
	if !store.IsValidBlobHash(contentHash) {
		writeErr(w, 400, "blob not uploaded")
		return
	}
	blobPath, err := a.Store.SafeBlobPath(contentHash)
	if err != nil {
		writeErr(w, 400, "invalid hash")
		return
	}
	if _, err := os.Stat(blobPath); err != nil {
		writeErr(w, 400, "blob missing")
		return
	}
	nodeID := uuid.NewString()
	revID := uuid.NewString()
	now := store.Now()
	tx, err := a.Store.DB.Begin()
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer tx.Rollback()
	// 在事务内重新判定同名：init 与 complete 之间可能有他人已创建同名文件
	finalName := filename
	overwrite := false
	var existingID, existingType string
	var existingSize int64
	errExist := tx.QueryRow(`SELECT id,type,size FROM nodes WHERE parent_id=? AND name=? AND status='active'`, parentID, filename).Scan(&existingID, &existingType, &existingSize)
	switch {
	case errors.Is(errExist, sql.ErrNoRows):
		// 无同名，按原名创建
	case errExist != nil:
		writeErr(w, 500, "internal error")
		return
	case conflict == conflictOverwrite && existingType == "file":
		overwrite = true
		nodeID = existingID
	case conflict == conflictRename:
		name, err := freeNodeName(tx, parentID, filename)
		if err != nil {
			writeErr(w, 409, "name conflict")
			return
		}
		finalName = name
	default:
		writeErr(w, 409, "name conflict")
		return
	}
	if overwrite {
		var maxVer int
		_ = tx.QueryRow(`SELECT COALESCE(MAX(version_no),0) FROM revisions WHERE node_id=?`, nodeID).Scan(&maxVer)
		_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
			VALUES(?,?,?,?,?,?,?,?,?)`, revID, c.TenantID, nodeID, contentHash, maxVer+1, c.UserID, "覆盖上传（新版本）", "upload", now)
		_, _ = tx.Exec(`UPDATE nodes SET current_revision_id=?, content_hash=?, size=?, updated_at=?, updated_by=? WHERE id=?`,
			revID, contentHash, size, now, c.UserID, nodeID)
		delta := size - existingSize
		_, _ = tx.Exec(`UPDATE quotas SET used_bytes=MAX(0, used_bytes+?), reserved_bytes=CASE WHEN reserved_bytes>=? THEN reserved_bytes-? ELSE 0 END WHERE workspace_id=?`, delta, reserved, reserved, wsID)
	} else {
		_, err = tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,current_revision_id,size,content_hash,inherit_acl,created_by,updated_by,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			nodeID, c.TenantID, wsID, parentID, finalName, "file", "active", revID, size, contentHash, 1, c.UserID, c.UserID, now, now)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				writeErr(w, 409, "name conflict")
				return
			}
			writeErr(w, 500, "internal error")
			return
		}
		_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
			VALUES(?,?,?,?,?,?,?,?,?)`, revID, c.TenantID, nodeID, contentHash, 1, c.UserID, "upload", "upload", now)
		_, _ = tx.Exec(`UPDATE quotas SET used_bytes=used_bytes+?, reserved_bytes=CASE WHEN reserved_bytes>=? THEN reserved_bytes-? ELSE 0 END WHERE workspace_id=?`, size, reserved, reserved, wsID)
	}
	_, _ = tx.Exec(`UPDATE upload_sessions SET status='completed' WHERE id=?`, uploadID)
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	_ = os.Remove(filepath.Join(a.Cfg.DataDir, "uploads_"+uploadID+".tok"))
	a.audit(c.TenantID, c.UserID, "file.upload", "node", nodeID, finalName)
	writeJSON(w, 201, map[string]any{
		"id": nodeID, "revision_id": revID, "content_hash": contentHash,
		"name": finalName, "renamed": finalName != filename, "overwritten": overwrite,
	})
}

func (a *App) handleDedupeChallenge(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		ContentHash string `json:"content_hash"`
		Size        int64  `json:"size"`
	}
	if err := readJSON(r, &req); err != nil || !store.IsValidBlobHash(req.ContentHash) || req.Size <= 0 {
		writeErr(w, 400, "invalid")
		return
	}
	path, err := a.Store.SafeBlobPath(req.ContentHash)
	if err != nil {
		writeErr(w, 400, "invalid hash")
		return
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() != req.Size {
		writeJSON(w, 200, map[string]any{"exists": false})
		return
	}
	// issue random ranges
	ranges := []map[string]int{}
	for i := 0; i < 3; i++ {
		off := int64(0)
		if st.Size() > 64 {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			off = int64(b[0]) % (st.Size() - 32)
		}
		ranges = append(ranges, map[string]int{"offset": int(off), "length": 32})
	}
	chalID := uuid.NewString()
	raw, _ := json.Marshal(ranges)
	_ = os.WriteFile(filepath.Join(a.Cfg.DataDir, "chal_"+chalID+"_"+c.UserID), raw, 0o600)
	writeJSON(w, 200, map[string]any{"exists": true, "challenge_id": chalID, "ranges": ranges})
}

func (a *App) handleDedupeVerify(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	parentID := chiURLParam(r, "id")
	var req struct {
		ChallengeID string   `json:"challenge_id"`
		ContentHash string   `json:"content_hash"`
		Filename    string   `json:"filename"`
		Size        int64    `json:"size"`
		Proofs      []string `json:"proofs"`
	}
	if err := readJSON(r, &req); err != nil || !store.IsValidBlobHash(req.ContentHash) || !isValidNodeName(req.Filename) {
		writeErr(w, 400, "invalid")
		return
	}
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, parentID, nil)
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	raw, err := os.ReadFile(filepath.Join(a.Cfg.DataDir, "chal_"+req.ChallengeID+"_"+c.UserID))
	if err != nil {
		writeErr(w, 400, "challenge expired")
		return
	}
	var ranges []map[string]int
	_ = json.Unmarshal(raw, &ranges)
	blobPath, err := a.Store.SafeBlobPath(req.ContentHash)
	if err != nil {
		writeErr(w, 400, "invalid hash")
		return
	}
	f, err := os.Open(blobPath)
	if err != nil {
		writeErr(w, 400, "blob missing")
		return
	}
	defer f.Close()
	if len(req.Proofs) != len(ranges) {
		writeErr(w, 403, "possession proof failed")
		return
	}
	for i, rg := range ranges {
		buf := make([]byte, rg["length"])
		_, err := f.ReadAt(buf, int64(rg["offset"]))
		if err != nil && err != io.EOF {
			writeErr(w, 403, "possession proof failed")
			return
		}
		sum := sha256.Sum256(buf)
		if hex.EncodeToString(sum[:]) != req.Proofs[i] {
			writeErr(w, 403, "possession proof failed")
			return
		}
	}
	var wsID string
	_ = a.Store.DB.QueryRow(`SELECT workspace_id FROM nodes WHERE id=?`, parentID).Scan(&wsID)
	nodeID := uuid.NewString()
	revID := uuid.NewString()
	now := store.Now()
	tx, _ := a.Store.DB.Begin()
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,current_revision_id,size,content_hash,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		nodeID, c.TenantID, wsID, parentID, req.Filename, "file", "active", revID, req.Size, req.ContentHash, 1, c.UserID, c.UserID, now, now)
	if err != nil {
		writeErr(w, 409, "name conflict or db")
		return
	}
	_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, revID, c.TenantID, nodeID, req.ContentHash, 1, c.UserID, "dedupe", "upload", now)
	_, _ = tx.Exec(`UPDATE quotas SET used_bytes=used_bytes+? WHERE workspace_id=?`, req.Size, wsID)
	_ = tx.Commit()
	writeJSON(w, 201, map[string]any{"id": nodeID, "deduped": true})
}

func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	share := a.shareCtx(c)
	perm, allowDL, err := a.effectivePerm(c.TenantID, c.UserID, id, share)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	if !allowDL {
		writeErr(w, 403, "download not allowed")
		return
	}
	var hash, name string
	var size int64
	err = a.Store.DB.QueryRow(`SELECT content_hash,name,size FROM nodes WHERE id=? AND status='active'`, id).Scan(&hash, &name, &size)
	if err != nil || hash == "" {
		writeErr(w, 404, "not found")
		return
	}
	a.audit(c.TenantID, c.UserID, "file.download", "node", id, name)
	a.touchAccess(c.UserID, id)
	wmText, wmSty := "", ""
	if wm := a.watermarkForNode(c.TenantID, c.UserID, id); wm.Enabled && wm.OnDownload && wm.Rendered != "" {
		wmText, wmSty = wm.Rendered, wm.style().String()
	}
	writeJSON(w, 200, map[string]any{
		"url":      a.signBlobURLWithWM(hash, name, wmText, wmSty, 10*time.Minute),
		"filename": name,
		"size":     size,
		"kind":     filetype.KindOf(name),
		"mime":     filetype.MimeOf(name),
	})
}

func (a *App) handleGetBlob(w http.ResponseWriter, r *http.Request) {
	hash := chiURLParam(r, "hash")
	if !store.IsValidBlobHash(hash) {
		writeErr(w, 400, "invalid hash")
		return
	}
	name, wmText, wmSty, ok := a.verifyBlobRequestWM(r, hash)
	if !ok {
		writeErr(w, 403, "invalid or expired blob token")
		return
	}
	path, err := a.Store.SafeBlobPath(hash)
	if err != nil {
		writeErr(w, 400, "invalid hash")
		return
	}
	if wmText != "" {
		if stamped, mime, ok := watermarkImageFile(path, name, wmText, parseWMStyle(wmSty)); ok {
			w.Header().Set("Content-Type", mime)
			w.Header().Set("X-Fasteda-Watermarked", "1")
			if r.URL.Query().Get("inline") != "1" {
				w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
			} else {
				w.Header().Set("Content-Disposition", "inline; filename=\""+name+"\"")
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(stamped)
			return
		}
	}
	w.Header().Set("Content-Type", filetype.MimeOf(name))
	if r.URL.Query().Get("inline") != "1" {
		w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
	} else {
		w.Header().Set("Content-Disposition", "inline; filename=\""+name+"\"")
	}
	http.ServeFile(w, r, path)
}

func (a *App) handlePreview(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, allowDL, err := a.effectivePerm(c.TenantID, c.UserID, id, a.shareCtx(c))
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var hash, name string
	var size int64
	err = a.Store.DB.QueryRow(`SELECT content_hash,name,size FROM nodes WHERE id=? AND status='active'`, id).Scan(&hash, &name, &size)
	if err != nil || hash == "" {
		writeErr(w, 404, "not found")
		return
	}
	a.touchAccess(c.UserID, id)
	kind := filetype.KindOf(name)
	url := a.signBlobURL(hash, name, 10*time.Minute) + "&inline=1"
	wm := a.watermarkForNode(c.TenantID, c.UserID, id)
	var wmOut any
	if wm.Enabled {
		wmOut = wm
	}
	switch kind {
	case filetype.KindText:
		data, err := os.ReadFile(a.Store.BlobPath(hash))
		if err != nil {
			writeErr(w, 500, "read failed")
			return
		}
		if len(data) > 2<<20 {
			writeJSON(w, 200, map[string]any{"kind": kind, "too_large": true, "url": url, "name": name, "size": size, "watermark": wmOut, "allow_download": allowDL})
			return
		}
		writeJSON(w, 200, map[string]any{"kind": kind, "name": name, "size": size, "text": string(data), "url": url, "watermark": wmOut, "allow_download": allowDL})
	case filetype.KindImage:
		writeJSON(w, 200, map[string]any{"kind": kind, "name": name, "size": size, "url": url, "mime": filetype.MimeOf(name), "watermark": wmOut, "allow_download": allowDL})
	case filetype.KindPDF:
		// 不返回原 PDF 的 blob URL，避免浏览器自带查看器绕过「禁止下载 / 水印」。
		out := map[string]any{
			"kind": kind, "name": name, "size": size, "mime": filetype.MimeOf(name),
			"viewer": "pages", "allow_download": allowDL, "watermark": wmOut,
			"page_url": "/api/v1/nodes/" + id + "/pdf/pages/{page}",
		}
		if _, cached := a.pdfPageCountCached(hash); !cached {
			// 首次渲染可能需要数十秒：后台渲染，最多等 2.5 秒；未完成则返回 rendering，前端轮询
			done := a.startPDFRender(hash)
			select {
			case <-done:
			case <-time.After(2500 * time.Millisecond):
				out["viewer"] = "rendering"
				out["pages"] = 0
				out["message"] = "正在生成页面（大文件可能需要几十秒），请稍候…"
				writeJSON(w, 200, out)
				return
			}
		}
		n, err := a.ensurePDFPages(hash)
		if err != nil {
			out["viewer"] = "unavailable"
			out["pages"] = 0
			out["message"] = pdfPreviewUnavailableMessage(err)
			writeJSON(w, 200, out)
			return
		}
		out["pages"] = n
		writeJSON(w, 200, out)
	case filetype.KindOffice:
		msg := "Office 文件请使用「在线打开」查看（内置编辑器，无需额外安装）。"
		if allowDL {
			msg = "Office 文件请使用「在线打开」查看（内置编辑器，无需额外安装），或下载后用本地软件打开。"
		}
		writeJSON(w, 200, map[string]any{
			"kind": kind, "name": name, "size": size, "url": url, "watermark": wmOut, "allow_download": allowDL,
			"message": msg,
		})
	default:
		msg := "暂不支持在线预览。"
		if allowDL {
			msg = "暂不支持在线预览，请下载。"
		}
		writeJSON(w, 200, map[string]any{"kind": kind, "name": name, "size": size, "url": url, "message": msg, "watermark": wmOut, "allow_download": allowDL})
	}
}

func (a *App) handleTrash(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	if err := a.trashNode(c.TenantID, c.UserID, id); err != nil {
		if err.Error() == "forbidden" {
			writeErr(w, 403, "forbidden")
			return
		}
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) trashNode(tenantID, userID, id string) error {
	perm, _, err := a.effectivePerm(tenantID, userID, id, nil)
	if err != nil || !perm.Allows(PermManage) {
		return errString("forbidden")
	}
	var parent sql.NullString
	var status string
	if err := a.Store.DB.QueryRow(`SELECT parent_id,status FROM nodes WHERE id=? AND tenant_id=?`, id, tenantID).Scan(&parent, &status); err != nil {
		return errString("not found")
	}
	if status != "active" {
		return errString("not active")
	}
	now := store.Now()
	tx, err := a.Store.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`UPDATE nodes SET status='trashed', updated_at=? WHERE id=?`, now, id)
	_, _ = tx.Exec(`INSERT OR REPLACE INTO trash_meta(node_id,original_parent_id,trashed_at,purge_at) VALUES(?,?,?,?)`,
		id, parent.String, now, time.Now().Add(30*24*time.Hour).UTC().Format(time.RFC3339Nano))
	if err := tx.Commit(); err != nil {
		return err
	}
	a.audit(tenantID, userID, "file.trash", "node", id, "")
	return nil
}

func (a *App) isDescendant(ancestorID, maybeChildID string) bool {
	cur := maybeChildID
	for i := 0; i < 64 && cur != ""; i++ {
		if cur == ancestorID {
			return true
		}
		var parent sql.NullString
		if err := a.Store.DB.QueryRow(`SELECT parent_id FROM nodes WHERE id=?`, cur).Scan(&parent); err != nil {
			return false
		}
		if !parent.Valid {
			return false
		}
		cur = parent.String
	}
	return false
}

func (a *App) moveNode(tenantID, userID, id, newParent string) error {
	if id == "" || newParent == "" {
		return errString("invalid")
	}
	if id == newParent {
		return errString("cannot move into self")
	}
	perm, _, err := a.effectivePerm(tenantID, userID, id, nil)
	if err != nil || !perm.Allows(PermManage) {
		return errString("forbidden")
	}
	pperm, _, err := a.effectivePerm(tenantID, userID, newParent, nil)
	if err != nil || !pperm.Allows(PermEdit) {
		return errString("forbidden target")
	}
	var name, typ, status, wsID string
	var oldParent sql.NullString
	if err := a.Store.DB.QueryRow(`SELECT name,type,status,workspace_id,parent_id FROM nodes WHERE id=? AND tenant_id=?`, id, tenantID).
		Scan(&name, &typ, &status, &wsID, &oldParent); err != nil {
		return errString("not found")
	}
	if status != "active" {
		return errString("not active")
	}
	var targetType, targetWS, targetStatus string
	if err := a.Store.DB.QueryRow(`SELECT type,workspace_id,status FROM nodes WHERE id=? AND tenant_id=?`, newParent, tenantID).
		Scan(&targetType, &targetWS, &targetStatus); err != nil || targetType != "folder" || targetStatus != "active" {
		return errString("target must be folder")
	}
	if targetWS != wsID {
		return errString("cross workspace not allowed")
	}
	if typ == "folder" && a.isDescendant(id, newParent) {
		return errString("cannot move into descendant")
	}
	if oldParent.Valid && oldParent.String == newParent {
		return nil
	}
	var clash int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM nodes WHERE parent_id=? AND name=? AND status='active' AND id!=?`, newParent, name, id).Scan(&clash)
	if clash > 0 {
		return errString("name exists in target")
	}
	_, err = a.Store.DB.Exec(`UPDATE nodes SET parent_id=?, updated_at=?, updated_by=? WHERE id=?`, newParent, store.Now(), userID, id)
	if err != nil {
		return err
	}
	a.audit(tenantID, userID, "file.move", "node", id, newParent)
	return nil
}

func (a *App) handleMove(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	var req struct {
		ParentID string `json:"parent_id"`
	}
	if err := readJSON(r, &req); err != nil || req.ParentID == "" {
		writeErr(w, 400, "parent_id required")
		return
	}
	if err := a.moveNode(c.TenantID, c.UserID, id, req.ParentID); err != nil {
		msg := err.Error()
		switch msg {
		case "forbidden", "forbidden target":
			writeErr(w, 403, msg)
		case "not found":
			writeErr(w, 404, msg)
		default:
			writeErr(w, 400, msg)
		}
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleBatchMove(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		IDs      []string `json:"ids"`
		ParentID string   `json:"parent_id"`
	}
	if err := readJSON(r, &req); err != nil || req.ParentID == "" || len(req.IDs) == 0 {
		writeErr(w, 400, "ids and parent_id required")
		return
	}
	var moved []string
	var failed []map[string]string
	for _, id := range req.IDs {
		if err := a.moveNode(c.TenantID, c.UserID, id, req.ParentID); err != nil {
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		moved = append(moved, id)
	}
	writeJSON(w, 200, map[string]any{"moved": moved, "failed": failed})
}

func (a *App) handleBatchTrash(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 {
		writeErr(w, 400, "ids required")
		return
	}
	var okIDs []string
	var failed []map[string]string
	for _, id := range req.IDs {
		if err := a.trashNode(c.TenantID, c.UserID, id); err != nil {
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		okIDs = append(okIDs, id)
	}
	writeJSON(w, 200, map[string]any{"trashed": okIDs, "failed": failed})
}

func (a *App) handleRestoreTrash(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	item, err := a.restoreTrashNode(c.TenantID, c.UserID, id)
	if err != nil {
		msg := err.Error()
		if msg == "forbidden" {
			writeErr(w, 403, msg)
			return
		}
		if msg == "not in trash" {
			writeErr(w, 404, msg)
			return
		}
		writeErr(w, 409, msg)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "name": item["name"], "parent_id": item["parent_id"]})
}

func (a *App) handleSetACL(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermManage) {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		InheritACL    *bool `json:"inherit_acl"`
		AllowDownload *bool `json:"allow_download"`
		Entries       []struct {
			PrincipalType string `json:"principal_type"`
			PrincipalID   string `json:"principal_id"`
			Email         string `json:"email"`
			Permission    string `json:"permission"`
		} `json:"entries"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if req.InheritACL != nil {
		v := 0
		if *req.InheritACL {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE nodes SET inherit_acl=? WHERE id=?`, v, id)
	}
	if req.AllowDownload != nil {
		v := 0
		if *req.AllowDownload {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE nodes SET allow_download=? WHERE id=?`, v, id)
	}
	if req.Entries != nil {
		_, _ = a.Store.DB.Exec(`DELETE FROM acl_entries WHERE node_id=?`, id)
		var nodeName string
		_ = a.Store.DB.QueryRow(`SELECT name FROM nodes WHERE id=?`, id).Scan(&nodeName)
		var actorName string
		_ = a.Store.DB.QueryRow(`SELECT display_name FROM users WHERE id=?`, c.UserID).Scan(&actorName)
		sawActor := false
		for _, e := range req.Entries {
			pid := e.PrincipalID
			ptype := e.PrincipalType
			if ptype == "" {
				ptype = "user"
			}
			if e.Email != "" {
				_ = a.Store.DB.QueryRow(`SELECT id FROM users WHERE email=? AND tenant_id=?`, e.Email, c.TenantID).Scan(&pid)
			}
			if pid == "" || e.Permission == "" {
				continue
			}
			_, _ = a.Store.DB.Exec(`INSERT INTO acl_entries(id,tenant_id,node_id,principal_type,principal_id,permission,created_at) VALUES(?,?,?,?,?,?,?)`,
				uuid.NewString(), c.TenantID, id, ptype, pid, e.Permission, store.Now())
			if ptype == "user" && pid == c.UserID {
				sawActor = true
			}
			if ptype == "user" {
				a.notifyUser(c.TenantID, pid, "share.acl", "有人共享了文件给你",
					actorName+" 将「"+nodeName+"」共享为 "+e.Permission, "node", id, c.UserID)
			}
		}
		// Breaking inheritance must not lock the manager out of their own node.
		if !sawActor {
			_, _ = a.Store.DB.Exec(`INSERT INTO acl_entries(id,tenant_id,node_id,principal_type,principal_id,permission,created_at) VALUES(?,?,?,?,?,?,?)`,
				uuid.NewString(), c.TenantID, id, "user", c.UserID, "owner", store.Now())
		}
	}
	a.audit(c.TenantID, c.UserID, "acl.update", "node", id, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) shareCtx(c *authutil.Claims) *shareCtx {
	if c == nil || !c.ShareMode {
		return nil
	}
	if c.ShareID == "" || c.TenantID == "" {
		return &shareCtx{Invalid: true}
	}
	var tenantID, nodeID, perm string
	var allow, revoked int
	var exp sql.NullString
	var maxVisits, visitCount sql.NullInt64
	err := a.Store.DB.QueryRow(
		`SELECT tenant_id, node_id, permission, allow_download, revoked, expire_at, max_visits, visit_count FROM share_links WHERE id=? AND tenant_id=?`,
		c.ShareID, c.TenantID,
	).Scan(&tenantID, &nodeID, &perm, &allow, &revoked, &exp, &maxVisits, &visitCount)
	if err != nil || revoked != 0 {
		return &shareCtx{Invalid: true}
	}
	if c.ShareNodeID != "" && c.ShareNodeID != nodeID {
		return &shareCtx{Invalid: true}
	}
	if exp.Valid && exp.String != "" {
		if t, perr := time.Parse(time.RFC3339Nano, exp.String); perr == nil && time.Now().After(t) {
			return &shareCtx{Invalid: true}
		}
	}
	if maxVisits.Valid && visitCount.Valid && visitCount.Int64 > maxVisits.Int64 {
		return &shareCtx{Invalid: true}
	}
	return &shareCtx{
		ID:            c.ShareID,
		TenantID:      tenantID,
		NodeID:        nodeID,
		Permission:    perm,
		AllowDownload: allow == 1,
	}
}

func (a *App) isDescendantInTenant(tenantID, ancestorID, maybeChildID string) bool {
	cur := maybeChildID
	for i := 0; i < 64 && cur != ""; i++ {
		if cur == ancestorID {
			return true
		}
		var parent sql.NullString
		var status string
		if err := a.Store.DB.QueryRow(`SELECT parent_id, status FROM nodes WHERE id=? AND tenant_id=?`, cur, tenantID).Scan(&parent, &status); err != nil || status != "active" {
			return false
		}
		if !parent.Valid {
			return false
		}
		cur = parent.String
	}
	return false
}

func (a *App) handleNodeMeta(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, allowDL, err := a.effectivePerm(c.TenantID, c.UserID, id, a.shareCtx(c))
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var name, typ, status, wsID string
	var size int64
	var hash sql.NullString
	var parent sql.NullString
	_ = a.Store.DB.QueryRow(`SELECT name,type,status,size,content_hash,workspace_id,parent_id FROM nodes WHERE id=?`, id).
		Scan(&name, &typ, &status, &size, &hash, &wsID, &parent)
	kind := string(filetype.KindFolder)
	if typ != "folder" {
		kind = string(filetype.KindOf(name))
	}
	var wsName, wsKind string
	_ = a.Store.DB.QueryRow(`SELECT name,kind FROM workspaces WHERE id=?`, wsID).Scan(&wsName, &wsKind)
	writeJSON(w, 200, map[string]any{
		"id": id, "name": name, "type": typ, "status": status, "size": size, "kind": kind,
		"mime": filetype.MimeOf(name), "can_builtin_edit": filetype.CanBuiltinEdit(name),
		"needs_document_server": filetype.NeedsDocumentServer(name),
		"content_hash":          hash.String, "permission": permName(perm), "allow_download": allowDL,
		"watermark": a.Cfg.Features.Watermark, "office_provider": a.Cfg.Office.Provider,
		"workspace_id": wsID, "workspace_name": wsName, "workspace_kind": wsKind,
		"parent_id": parent.String, "path": a.nodePath(c.TenantID, id),
		"favorited": a.isFavorited(c.UserID, id),
	})
}
