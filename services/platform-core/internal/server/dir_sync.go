package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

type DirectoryUser struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Department  string `json:"department"`
	Source      string `json:"-"` // sync | import | jit
	RunID       string `json:"-"` // sync run marker used to detect accounts missing from the directory
}

type dirSyncResult struct {
	Created    int    `json:"created"`
	Updated    int    `json:"updated"`
	Missing    int    `json:"missing"`  // bindings not seen in this full sync
	Disabled   int    `json:"disabled"` // of those, accounts auto-disabled by the connector policy
	Total      int    `json:"total"`
	Summary    string `json:"summary"`
	LastSyncAt string `json:"last_sync_at"`
}

func directorySubject(typ, username string) string {
	prefix := "ad"
	if typ == "freeipa" {
		prefix = "ipa"
	}
	return prefix + ":" + strings.TrimSpace(username)
}

// domainFromBaseDN turns "DC=do2,DC=cn" into "do2.cn".
func domainFromBaseDN(baseDN string) string {
	var dcs []string
	for _, part := range strings.Split(baseDN, ",") {
		part = strings.TrimSpace(part)
		if len(part) < 4 || !strings.EqualFold(part[:3], "dc=") {
			continue
		}
		v := strings.TrimSpace(part[3:])
		if v != "" {
			dcs = append(dcs, strings.ToLower(v))
		}
	}
	if len(dcs) == 0 {
		return ""
	}
	return strings.Join(dcs, ".")
}

func looksLikeIPHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if strings.HasPrefix(h, "[") { // [::1]
		return true
	}
	dots, digits := 0, 0
	for _, r := range h {
		switch {
		case r == '.':
			dots++
		case r >= '0' && r <= '9':
			digits++
		case r == ':': // v6 or host:port without brackets
			return true
		default:
			return false
		}
	}
	return dots >= 3 && digits > 0
}

// directoryAccountEmail builds username@域名. Prefer Base DN (dc=do2,dc=cn → do2.cn);
// never fall back to a bare IP host like 192.168.122.12.
func directoryAccountEmail(username, baseDN, host string) string {
	u := strings.TrimSpace(username)
	if u == "" {
		return ""
	}
	if strings.Contains(u, "@") {
		return u
	}
	if dom := domainFromBaseDN(baseDN); dom != "" {
		return u + "@" + dom
	}
	h := strings.TrimSpace(host)
	if h != "" && !looksLikeIPHost(h) {
		return u + "@" + strings.ToLower(h)
	}
	return u + "@corp.local"
}

func defaultDirEmail(username, host string) string {
	return directoryAccountEmail(username, "", host)
}

func (a *App) rewriteDirectoryUserEmail(tenantID, userID, want string) string {
	want = strings.TrimSpace(want)
	if want == "" || userID == "" {
		return ""
	}
	var cur string
	_ = a.Store.DB.QueryRow(`SELECT email FROM users WHERE id=? AND tenant_id=?`, userID, tenantID).Scan(&cur)
	if strings.EqualFold(cur, want) {
		return cur
	}
	var other string
	err := a.Store.DB.QueryRow(`SELECT id FROM users WHERE tenant_id=? AND lower(email)=lower(?) AND id<>?`, tenantID, want, userID).Scan(&other)
	if err == nil {
		return cur // keep current if the target address is taken
	}
	if _, err := a.Store.DB.Exec(`UPDATE users SET email=? WHERE id=? AND tenant_id=?`, want, userID, tenantID); err != nil {
		return cur
	}
	return want
}

// provisionDirectoryUser idempotently creates/updates a Fasteda user from an AD/FreeIPA account,
// creates their personal workspace + quota if new, assigns department org unit, and records directory_bindings.
func (a *App) provisionDirectoryUser(tenantID, connectorID, typ, host, baseDN string, du DirectoryUser, actorID string) (userID, email string, created bool, err error) {
	du.Username = strings.TrimSpace(du.Username)
	if du.Username == "" {
		return "", "", false, fmt.Errorf("empty username")
	}
	if strings.TrimSpace(du.DisplayName) == "" {
		du.DisplayName = du.Username
	}
	if du.Source == "" {
		du.Source = "sync"
	}
	// Sync / JIT accounts use username@域名 from Base DN. Import may supply an explicit email.
	if du.Source != "import" || strings.TrimSpace(du.Email) == "" {
		du.Email = directoryAccountEmail(du.Username, baseDN, host)
	}
	subject := directorySubject(typ, du.Username)
	now := store.Now()
	seen := func(uid string) {
		_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET status='active', last_seen_at=?, seen_run=? WHERE tenant_id=? AND connector_id=? AND user_id=?`,
			now, du.RunID, tenantID, connectorID, uid)
		// an account that was only disabled because it had vanished from the directory is back
		_, _ = a.Store.DB.Exec(`UPDATE users SET disabled=0 WHERE id=? AND id IN (SELECT user_id FROM directory_bindings WHERE user_id=? AND connector_id=? AND auto_disabled=1)`, uid, uid, connectorID)
		_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET auto_disabled=0 WHERE user_id=? AND connector_id=?`, uid, connectorID)
	}

	// 1. Check existing directory binding first
	var existingUID, existingEmail string
	err = a.Store.DB.QueryRow(`SELECT u.id, u.email FROM directory_bindings b JOIN users u ON u.id=b.user_id
		WHERE b.tenant_id=? AND b.connector_id=? AND b.directory_subject=?`, tenantID, connectorID, subject).
		Scan(&existingUID, &existingEmail)
	if err == nil {
		_, _ = a.Store.DB.Exec(`UPDATE users SET display_name=? WHERE id=?`, du.DisplayName, existingUID)
		existingEmail = a.rewriteDirectoryUserEmail(tenantID, existingUID, du.Email)
		if du.Department != "" {
			a.ensureUserDepartment(tenantID, existingUID, du.Department)
		}
		seen(existingUID)
		return existingUID, existingEmail, false, nil
	}

	// 2. Check if user with same email already exists in this tenant -> attach binding
	err = a.Store.DB.QueryRow(`SELECT id, email FROM users WHERE tenant_id=? AND email=?`, tenantID, du.Email).
		Scan(&existingUID, &existingEmail)
	if err == nil {
		if actorID == "" {
			actorID = existingUID
		}
		_, _ = a.Store.DB.Exec(`INSERT OR IGNORE INTO directory_bindings(id,tenant_id,user_id,connector_id,directory_subject,directory_username,bound_at,bound_by,source)
			VALUES(?,?,?,?,?,?,?,?,?)`, uuid.NewString(), tenantID, existingUID, connectorID, subject, du.Username, now, actorID, du.Source)
		_, _ = a.Store.DB.Exec(`UPDATE users SET display_name=? WHERE id=?`, du.DisplayName, existingUID)
		if du.Department != "" {
			a.ensureUserDepartment(tenantID, existingUID, du.Department)
		}
		seen(existingUID)
		return existingUID, existingEmail, false, nil
	}

	// 3. Provision brand-new Fasteda user + personal workspace + quota + binding
	userID = uuid.NewString()
	wsID := uuid.NewString()
	rootID := uuid.NewString()
	randPass, _ := authutil.RandomToken(24)
	hash, err := authutil.HashPassword(randPass)
	if err != nil {
		return "", "", false, err
	}
	if actorID == "" {
		actorID = userID
	}
	storageID := a.defaultStorageID(tenantID)
	tx, err := a.Store.DB.Begin()
	if err != nil {
		return "", "", false, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO users(id,tenant_id,email,display_name,password_hash,created_at,role) VALUES(?,?,?,?,?,?,?)`,
		userID, tenantID, du.Email, du.DisplayName, hash, now, "user"); err != nil {
		return "", "", false, err
	}
	_, _ = tx.Exec(`INSERT INTO workspaces(id,tenant_id,name,kind,owner_id,created_at,storage_id) VALUES(?,?,?,?,?,?,?)`,
		wsID, tenantID, "我的文件", "personal", userID, now, storageID)
	_, _ = tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, rootID, tenantID, wsID, nil, "我的文件", "folder", "active", 0, 1, userID, userID, now, now)
	_, _ = tx.Exec(`INSERT INTO quotas(workspace_id,tenant_id,limit_bytes,used_bytes,reserved_bytes) VALUES(?,?,?,?,?)`,
		wsID, tenantID, int64(10<<30), 0, 0)
	_, _ = tx.Exec(`INSERT INTO directory_bindings(id,tenant_id,user_id,connector_id,directory_subject,directory_username,bound_at,bound_by,source)
		VALUES(?,?,?,?,?,?,?,?,?)`, uuid.NewString(), tenantID, userID, connectorID, subject, du.Username, now, actorID, du.Source)
	if err = tx.Commit(); err != nil {
		return "", "", false, err
	}
	seen(userID)
	if du.Department != "" {
		a.ensureUserDepartment(tenantID, userID, du.Department)
	}
	return userID, du.Email, true, nil
}

func (a *App) ensureUserDepartment(tenantID, userID, deptName string) {
	deptName = strings.TrimSpace(deptName)
	if deptName == "" {
		return
	}
	orgID := a.ensureDepartmentPath(tenantID, deptName) // 支持「研发部/前端组」多级路径
	if orgID == "" {
		return
	}
	if res, err := a.Store.DB.Exec(`INSERT OR IGNORE INTO user_org_units(user_id,org_unit_id) VALUES(?,?)`, userID, orgID); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			a.syncAllOrgGrants(tenantID) // 新加入部门的用户自动获得该部门被授予的空间权限
		}
	}
}

func (a *App) fetchDirectoryUsers(t ldapTarget) ([]DirectoryUser, error) {
	return listDirectoryUsers(t)
}

func (a *App) syncDirectoryConnector(connectorID, tenantID, actorID string) (dirSyncResult, error) {
	t, policy, err := a.loadLDAPTarget(connectorID, tenantID, true)
	if err != nil {
		return dirSyncResult{}, err
	}
	users, err := a.fetchDirectoryUsers(t)
	if err != nil {
		return dirSyncResult{}, err
	}
	res := dirSyncResult{Total: len(users), LastSyncAt: store.Now()}
	runID := uuid.NewString()
	for _, du := range users {
		du.Source, du.RunID = "sync", runID
		_, _, created, err := a.provisionDirectoryUser(tenantID, connectorID, t.Type, t.Host, t.BaseDN, du, actorID)
		if err != nil {
			continue
		}
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}
	res.Summary = fmt.Sprintf("新增 %d · 更新 %d · 共 %d 人", res.Created, res.Updated, res.Total)
	if len(users) > 0 { // never treat an empty/failed listing as "everyone left"
		res.Missing, res.Disabled = a.markMissingBindings(tenantID, connectorID, runID, policy)
		if res.Missing > 0 {
			res.Summary += fmt.Sprintf(" · 目录中已不存在 %d 人", res.Missing)
			if res.Disabled > 0 {
				res.Summary += fmt.Sprintf("（已自动停用 %d）", res.Disabled)
			}
		}
	}
	_, _ = a.Store.DB.Exec(`UPDATE directory_connectors SET last_sync_at=?, last_sync_summary=? WHERE id=?`,
		res.LastSyncAt, res.Summary, connectorID)
	a.audit(tenantID, actorID, "directory.sync", "connector", connectorID, res.Summary)
	a.syncEveryoneGrants(tenantID) // 同步可能新增、停用账号，全体成员授权需要跟上
	return res, nil
}

func (a *App) handleSyncConnector(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "id")
	res, err := a.syncDirectoryConnector(id, c.TenantID, c.UserID)
	if err != nil {
		if err == sql.ErrNoRows {
			writeErr(w, 404, "not found")
			return
		}
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

func (a *App) handleImportConnectorUsers(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "id")
	var typ, host, baseDN string
	if err := a.Store.DB.QueryRow(`SELECT type,host,COALESCE(base_dn,'') FROM directory_connectors WHERE id=? AND tenant_id=?`, id, c.TenantID).Scan(&typ, &host, &baseDN); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	var req struct {
		Users []DirectoryUser `json:"users"`
		CSV   string          `json:"csv"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	list := req.Users
	if strings.TrimSpace(req.CSV) != "" {
		for _, line := range strings.Split(req.CSV, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.Split(line, ",")
			du := DirectoryUser{Username: strings.TrimSpace(parts[0])}
			if len(parts) > 1 {
				du.DisplayName = strings.TrimSpace(parts[1])
			}
			if len(parts) > 2 {
				du.Email = strings.TrimSpace(parts[2])
			}
			if len(parts) > 3 {
				du.Department = strings.TrimSpace(parts[3])
			}
			if du.Username != "" {
				list = append(list, du)
			}
		}
	}
	if len(list) == 0 {
		writeErr(w, 400, "请提供至少一条用户信息")
		return
	}
	res := dirSyncResult{Total: len(list), LastSyncAt: store.Now()}
	for _, du := range list {
		du.Source, du.RunID = "import", uuid.NewString()
		_, _, created, err := a.provisionDirectoryUser(c.TenantID, id, typ, host, baseDN, du, c.UserID)
		if err != nil {
			continue
		}
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}
	res.Summary = fmt.Sprintf("导入新增 %d · 更新 %d · 共 %d 人", res.Created, res.Updated, res.Total)
	_, _ = a.Store.DB.Exec(`UPDATE directory_connectors SET last_sync_at=?, last_sync_summary=? WHERE id=?`,
		res.LastSyncAt, res.Summary, id)
	a.audit(c.TenantID, c.UserID, "directory.import", "connector", id, res.Summary)
	writeJSON(w, 200, res)
}

// startDirectoryAutoSync runs periodic background synchronization for connectors with auto_sync=1.
func (a *App) startDirectoryAutoSync() {
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			rows, err := a.Store.DB.Query(`SELECT id,tenant_id,COALESCE(sync_interval_min,60),COALESCE(last_sync_at,'') FROM directory_connectors WHERE enabled=1 AND COALESCE(auto_sync,0)=1`)
			if err != nil {
				continue
			}
			type job struct {
				id, tenantID, lastSync string
				intervalMin            int
			}
			var jobs []job
			for rows.Next() {
				var j job
				if rows.Scan(&j.id, &j.tenantID, &j.intervalMin, &j.lastSync) == nil {
					jobs = append(jobs, j)
				}
			}
			rows.Close()
			now := time.Now().UTC()
			for _, j := range jobs {
				if j.intervalMin < 5 {
					j.intervalMin = 60
				}
				if j.lastSync != "" {
					if t, err := time.Parse(time.RFC3339Nano, j.lastSync); err == nil {
						if now.Sub(t) < time.Duration(j.intervalMin)*time.Minute {
							continue
						}
					}
				}
				_, _ = a.syncDirectoryConnector(j.id, j.tenantID, "system:autosync")
			}
		}
	}()
}

// markMissingBindings flags accounts of a connector that were not seen in the latest full sync run.
// With policy "disable" they are also disabled (never tenant admins) and remembered via auto_disabled
// so that they come back automatically if the directory lists them again.
func (a *App) markMissingBindings(tenantID, connectorID, runID, policy string) (missing, disabled int) {
	rows, err := a.Store.DB.Query(`SELECT b.id,b.user_id,COALESCE(u.role,'user'),COALESCE(u.disabled,0)
		FROM directory_bindings b JOIN users u ON u.id=b.user_id
		WHERE b.tenant_id=? AND b.connector_id=? AND COALESCE(b.seen_run,'')<>?`, tenantID, connectorID, runID)
	if err != nil {
		return 0, 0
	}
	type row struct {
		bid, uid, role string
		dis            int
	}
	var list []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.bid, &r.uid, &r.role, &r.dis) == nil {
			list = append(list, r)
		}
	}
	rows.Close()
	for _, r := range list {
		_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET status='missing' WHERE id=?`, r.bid)
		missing++
		if policy == "disable" && r.dis == 0 && r.role != "admin" {
			_, _ = a.Store.DB.Exec(`UPDATE users SET disabled=1 WHERE id=?`, r.uid)
			_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET auto_disabled=1 WHERE id=?`, r.bid)
			disabled++
		}
	}
	return missing, disabled
}
