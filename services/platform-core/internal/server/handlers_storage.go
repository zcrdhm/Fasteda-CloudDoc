package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

// Storage locations: admins register extra directories (local disks, NAS / NFS / SMB mounts)
// and pick one when creating a space. Directories must live under the roots the server
// operator allows (FASTEDA_STORAGE_ROOTS, default <data dir>/storages), so a tenant admin can
// never point the server at arbitrary paths such as /etc.

func (a *App) storageAllowedRoots() []string {
	var out []string
	for _, r := range a.Cfg.StorageRoots {
		if abs, err := filepath.Abs(r); err == nil {
			out = append(out, filepath.Clean(abs))
		}
	}
	if len(out) == 0 {
		abs, _ := filepath.Abs(filepath.Join(a.Cfg.DataDir, "storages"))
		out = []string{abs}
	}
	return out
}

func pathWithin(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// resolveStoragePath validates an admin supplied directory and returns its absolute form.
func (a *App) resolveStoragePath(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", fmt.Errorf("请填写存储目录")
	}
	if strings.ContainsRune(input, 0) {
		return "", fmt.Errorf("目录无效")
	}
	roots := a.storageAllowedRoots()
	p := input
	if !filepath.IsAbs(p) {
		p = filepath.Join(roots[0], p)
	}
	p = filepath.Clean(p)
	var root string
	for _, r := range roots {
		if pathWithin(r, p) {
			root = r
			break
		}
	}
	if root == "" {
		return "", fmt.Errorf("目录必须位于允许的存储根目录内：%s（由服务器环境变量 FASTEDA_STORAGE_ROOTS 配置）", strings.Join(roots, "、"))
	}
	if _, err := os.Stat(root); err != nil {
		if len(a.Cfg.StorageRoots) > 0 {
			return "", fmt.Errorf("允许的存储根目录不存在或未挂载：%s", root)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return "", fmt.Errorf("无法创建存储根目录：%v", err)
		}
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return "", fmt.Errorf("无法创建目录：%v", err)
	}
	// a symlink inside the root must not lead outside of it
	realRoot, err1 := filepath.EvalSymlinks(root)
	realP, err2 := filepath.EvalSymlinks(p)
	if err1 != nil || err2 != nil || !pathWithin(realRoot, realP) {
		return "", fmt.Errorf("目录不能通过符号链接指向允许范围之外")
	}
	// never overlap with the data dir or another location
	dataAbs, _ := filepath.Abs(a.Cfg.DataDir)
	others := []string{dataAbs}
	if rows, err := a.Store.DB.Query(`SELECT root_path FROM storage_locations WHERE root_path<>''`); err == nil {
		for rows.Next() {
			var rp string
			if rows.Scan(&rp) == nil {
				others = append(others, rp)
			}
		}
		rows.Close()
	}
	dataReal := dataAbs
	if e, err := filepath.EvalSymlinks(dataAbs); err == nil {
		dataReal = e
	}
	defaultRoot := filepath.Join(dataReal, "storages")
	for _, o := range others {
		if o == "" {
			continue
		}
		ro := o
		if e, err := filepath.EvalSymlinks(o); err == nil {
			ro = e
		}
		if ro == dataReal && pathWithin(defaultRoot, realP) && realP != defaultRoot {
			continue // the built-in <data>/storages area is meant for locations
		}
		if pathWithin(ro, realP) || pathWithin(realP, ro) {
			return "", fmt.Errorf("目录不能与数据目录或已有存储位置重叠：%s", o)
		}
	}
	return realP, nil
}

// storageVisible tells whether the location may be used by the tenant, and whether it is enabled.
func (a *App) storageRow(tenantID, id string) (name string, enabled bool, ok bool) {
	var en int
	err := a.Store.DB.QueryRow(`SELECT name,enabled FROM storage_locations WHERE id=? AND (tenant_id='' OR tenant_id=?)`, id, tenantID).Scan(&name, &en)
	return name, en == 1, err == nil
}

// checkStorageUsable verifies a location can be chosen for a new space.
func (a *App) checkStorageUsable(tenantID, id string) error {
	_, enabled, ok := a.storageRow(tenantID, id)
	if !ok {
		return fmt.Errorf("存储位置不存在")
	}
	if !enabled {
		return fmt.Errorf("该存储位置已停用")
	}
	if !a.Store.StorageOnline(id) {
		return fmt.Errorf("该存储位置当前不可用（目录未挂载或不可写）")
	}
	return nil
}

// defaultStorageID is the location used by default for new spaces of the tenant.
func (a *App) defaultStorageID(tenantID string) string {
	var id string
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(default_storage_id,'') FROM tenants WHERE id=?`, tenantID).Scan(&id)
	if id != "" {
		if _, en, ok := a.storageRow(tenantID, id); ok && en && a.Store.StorageOnline(id) {
			return id
		}
	}
	return store.BuiltinStorageID
}

func (a *App) handleListStorage(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	rows, err := a.Store.DB.Query(`SELECT id,tenant_id,name,kind,root_path,note,enabled,created_at FROM storage_locations
		WHERE id='default' OR tenant_id=? ORDER BY CASE id WHEN 'default' THEN 0 ELSE 1 END, created_at`, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	def := a.defaultStorageID(c.TenantID)
	items := []map[string]any{}
	for rows.Next() {
		var id, tid, name, kind, root, note, created string
		var en int
		if err := rows.Scan(&id, &tid, &name, &kind, &root, &note, &en, &created); err != nil {
			continue
		}
		if id == store.BuiltinStorageID {
			root = a.Store.StorageRootPath(id)
		}
		it := map[string]any{
			"id": id, "name": name, "kind": kind, "path": root, "note": note, "enabled": en == 1,
			"builtin": id == store.BuiltinStorageID, "is_default": id == def, "created_at": created,
			"online": a.Store.StorageOnline(id),
		}
		if total, free, err := store.DiskUsage(root); err == nil {
			it["total_bytes"], it["free_bytes"] = total, free
		}
		var n int
		var used int64
		_ = a.Store.DB.QueryRow(`SELECT COUNT(1),COALESCE(SUM(q.used_bytes),0) FROM workspaces w LEFT JOIN quotas q ON q.workspace_id=w.id
			WHERE w.tenant_id=? AND COALESCE(w.storage_id,'default')=?`, c.TenantID, id).Scan(&n, &used)
		it["space_count"], it["used_bytes"] = n, used
		items = append(items, it)
	}
	writeJSON(w, 200, map[string]any{"items": items, "default_id": def, "allowed_roots": a.storageAllowedRoots()})
}

func (a *App) handleCreateStorage(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	var req struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		Note       string `json:"note"`
		SetDefault bool   `json:"set_default"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 60 {
		writeErr(w, 400, "请填写名称（60 字以内）")
		return
	}
	var dup int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM storage_locations WHERE name=? AND (tenant_id='' OR tenant_id=?)`, req.Name, c.TenantID).Scan(&dup)
	if dup > 0 {
		writeErr(w, 409, "名称已存在")
		return
	}
	root, err := a.resolveStoragePath(req.Path)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	id := uuid.NewString()
	if err := store.InitStorageRoot(root, id); err != nil {
		writeErr(w, 400, "目录不可用："+err.Error())
		return
	}
	if _, err := a.Store.DB.Exec(`INSERT INTO storage_locations(id,tenant_id,name,kind,root_path,note,enabled,created_at) VALUES(?,?,?,?,?,?,1,?)`,
		id, c.TenantID, req.Name, "local", root, strings.TrimSpace(req.Note), store.Now()); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	_ = a.Store.RefreshStorage()
	if req.SetDefault {
		_, _ = a.Store.DB.Exec(`UPDATE tenants SET default_storage_id=? WHERE id=?`, id, c.TenantID)
	}
	a.audit(c.TenantID, c.UserID, "admin.storage.create", "storage", id, req.Name+" "+root)
	writeJSON(w, 201, map[string]any{"id": id, "name": req.Name, "path": root})
}

func (a *App) handleUpdateStorage(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "id")
	var tid string
	if err := a.Store.DB.QueryRow(`SELECT tenant_id FROM storage_locations WHERE id=? AND (tenant_id='' OR tenant_id=?)`, id, c.TenantID).Scan(&tid); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	var req struct {
		Name       *string `json:"name"`
		Note       *string `json:"note"`
		Enabled    *bool   `json:"enabled"`
		SetDefault *bool   `json:"set_default"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	builtin := id == store.BuiltinStorageID
	if req.Name != nil && !builtin {
		n := strings.TrimSpace(*req.Name)
		if n == "" || len(n) > 60 {
			writeErr(w, 400, "请填写名称（60 字以内）")
			return
		}
		var dup int
		_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM storage_locations WHERE name=? AND id<>? AND (tenant_id='' OR tenant_id=?)`, n, id, c.TenantID).Scan(&dup)
		if dup > 0 {
			writeErr(w, 409, "名称已存在")
			return
		}
		_, _ = a.Store.DB.Exec(`UPDATE storage_locations SET name=? WHERE id=?`, n, id)
	}
	if req.Note != nil && !builtin {
		_, _ = a.Store.DB.Exec(`UPDATE storage_locations SET note=? WHERE id=?`, strings.TrimSpace(*req.Note), id)
	}
	if req.Enabled != nil && !builtin {
		if !*req.Enabled && a.defaultStorageID(c.TenantID) == id {
			writeErr(w, 409, "这是当前默认存储位置，请先把默认位置切换到其他存储再停用")
			return
		}
		en := 0
		if *req.Enabled {
			en = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE storage_locations SET enabled=? WHERE id=?`, en, id)
	}
	if req.SetDefault != nil && *req.SetDefault {
		if err := a.checkStorageUsable(c.TenantID, id); err != nil {
			writeErr(w, 409, err.Error())
			return
		}
		val := id
		if builtin {
			val = ""
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenants SET default_storage_id=? WHERE id=?`, val, c.TenantID)
	}
	a.audit(c.TenantID, c.UserID, "admin.storage.update", "storage", id, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleDeleteStorage(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "id")
	if id == store.BuiltinStorageID {
		writeErr(w, 400, "内置存储位置不能删除")
		return
	}
	var root string
	if err := a.Store.DB.QueryRow(`SELECT root_path FROM storage_locations WHERE id=? AND tenant_id=?`, id, c.TenantID).Scan(&root); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	var n int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspaces WHERE storage_id=?`, id).Scan(&n)
	if n > 0 {
		writeErr(w, 409, fmt.Sprintf("仍有 %d 个空间使用该存储位置，无法删除（可改为停用，停用后不能再用于新建空间）", n))
		return
	}
	if a.defaultStorageID(c.TenantID) == id {
		writeErr(w, 409, "这是当前默认存储位置，请先切换默认位置")
		return
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM storage_locations WHERE id=?`, id)
	_, _ = a.Store.DB.Exec(`UPDATE tenants SET default_storage_id='' WHERE id=? AND default_storage_id=?`, c.TenantID, id)
	_ = a.Store.RefreshStorage()
	a.audit(c.TenantID, c.UserID, "admin.storage.delete", "storage", id, root)
	writeJSON(w, 200, map[string]any{"ok": true, "note": "仅移除登记，目录内文件未被删除"})
}

// handleCheckStorage performs a write/read/delete probe on the location.
func (a *App) handleCheckStorage(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "id")
	if _, _, ok := a.storageRow(c.TenantID, id); !ok {
		writeErr(w, 404, "not found")
		return
	}
	data := []byte("fasteda storage check " + uuid.NewString())
	hash := authutil.HashBytes(data)
	res := map[string]any{"online": a.Store.StorageOnline(id)}
	if err := a.Store.WriteBlob(id, hash, data); err != nil {
		res["ok"], res["error"] = false, err.Error()
		writeJSON(w, 200, res)
		return
	}
	root := a.Store.StorageRootPath(id)
	p := filepath.Join(root, "blobs", hash[:2], hash[2:4], hash)
	b, err := os.ReadFile(p)
	_ = os.Remove(p)
	if err != nil || string(b) != string(data) {
		res["ok"], res["error"] = false, "读回校验失败"
		writeJSON(w, 200, res)
		return
	}
	res["ok"] = true
	if total, free, err := store.DiskUsage(root); err == nil {
		res["total_bytes"], res["free_bytes"] = total, free
	}
	writeJSON(w, 200, res)
}
