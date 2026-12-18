package server

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/config"
	"github.com/fasteda/drive/internal/store"
	"github.com/fasteda/drive/internal/version"
	"github.com/google/uuid"
)

type App struct {
	Cfg          config.Config
	Store        *store.Store
	mu           sync.Mutex
	loginLimiter *loginRateLimiter
	presence     presenceHub // 在线编辑“谁正在看/改这份文档”
	// mock directory users: username -> password
	MockDirUsers map[string]string

	netMu    sync.Mutex
	net      *listenerGroup
	settings ServerSettings
}

func New(cfg config.Config) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	st, err := store.Open(cfg.DatabaseURL, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	var mockUsers map[string]string
	if cfg.MockDirectoryEnable {
		pw := strings.TrimSpace(cfg.MockDirectoryPassword)
		if pw == "" {
			pw = randomHex(9)
			log.Printf("WARNING: FASTEDA_MOCK_DIRECTORY is on (demo only). Mock users ad.user / ipa.user use the one-time password %s; set FASTEDA_MOCK_DIRECTORY_PASSWORD to choose your own, and turn the mock directory off in production.", pw)
		} else {
			log.Printf("WARNING: FASTEDA_MOCK_DIRECTORY is on (demo only); do not enable it in production.")
		}
		mockUsers = map[string]string{"ad.user": pw, "ipa.user": pw}
	}
	a := &App{
		Cfg:          cfg,
		Store:        st,
		loginLimiter: newLoginRateLimiter(),
		MockDirUsers: mockUsers,
	}
	if err := a.ensureAdmin(); err != nil {
		_ = st.Close()
		return nil, err
	}
	a.startDirectoryAutoSync()
	a.startPDFCacheJanitor()
	a.loadNetworkSettings()
	return a, nil
}

func (a *App) Close() error {
	a.netMu.Lock()
	g := a.net
	a.net = nil
	a.netMu.Unlock()
	if g != nil {
		g.close()
	}
	return a.Store.Close()
}

var errAlreadyInitialized = errors.New("already initialized")

func (a *App) needsSetup() bool {
	var n int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&n); err != nil {
		return false
	}
	return n == 0
}

func (a *App) bootstrapInitialAdmin(email, displayName, password, orgName string) (string, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	email = strings.TrimSpace(email)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = "Administrator"
	}
	orgName = strings.TrimSpace(orgName)
	if orgName == "" {
		orgName = "Default"
	}

	var count int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&count); err != nil {
		return "", "", err
	}
	if count > 0 {
		return "", "", errAlreadyInitialized
	}

	tenantID := uuid.NewString()
	userID := uuid.NewString()
	wsID := uuid.NewString()
	now := store.Now()
	hash, err := authutil.HashPassword(password)
	if err != nil {
		return "", "", err
	}
	tx, err := a.Store.DB.Begin()
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO tenants(id,name,created_at) VALUES(?,?,?)`, tenantID, orgName, now); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO users(id,tenant_id,email,display_name,password_hash,created_at,role) VALUES(?,?,?,?,?,?,?)`,
		userID, tenantID, email, displayName, hash, now, "admin"); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO workspaces(id,tenant_id,name,kind,owner_id,created_at) VALUES(?,?,?,?,?,?)`,
		wsID, tenantID, "我的文件", "personal", userID, now); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role,direct_role) VALUES(?,?,?,?)`, wsID, userID, "owner", "owner"); err != nil {
		return "", "", err
	}
	rootID := uuid.NewString()
	if _, err := tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,NULL,?,?,?,?,?,?,?,?,?)`,
		rootID, tenantID, wsID, "/", "folder", "active", 0, 1, userID, userID, now, now); err != nil {
		return "", "", err
	}
	aclID := uuid.NewString()
	if _, err := tx.Exec(`INSERT INTO acl_entries(id,tenant_id,node_id,principal_type,principal_id,permission,created_at)
		VALUES(?,?,?,?,?,?,?)`, aclID, tenantID, rootID, "user", userID, "owner", now); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO quotas(tenant_id,workspace_id,limit_bytes,used_bytes,reserved_bytes) VALUES(?,?,?,?,?)`,
		tenantID, wsID, a.Cfg.QuotaDefaultBytes, 0, 0); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO tenant_settings(tenant_id,watermark_enabled,share_links_enabled,settings_json) VALUES(?,?,?,?)`,
		tenantID, 1, 1, `{}`); err != nil {
		return "", "", err
	}
	if a.Cfg.MockDirectoryEnable {
		connAD := uuid.NewString()
		connIPA := uuid.NewString()
		_, _ = tx.Exec(`INSERT INTO directory_connectors(id,tenant_id,type,host,port,use_tls,bind_dn,bind_password,base_dn,user_filter,attr_map_json,enabled,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			connAD, tenantID, "windows_ad", "mock-ad.local", 636, 1, "cn=bind", "x", "dc=example,dc=com", "(sAMAccountName={username})", `{}`, 1, now)
		_, _ = tx.Exec(`INSERT INTO directory_connectors(id,tenant_id,type,host,port,use_tls,bind_dn,bind_password,base_dn,user_filter,attr_map_json,enabled,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			connIPA, tenantID, "freeipa", "mock-ipa.local", 636, 1, "uid=bind", "x", "cn=accounts,dc=example,dc=com", "(uid={username})", `{}`, 1, now)
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return userID, tenantID, nil
}

func (a *App) ensureAdmin() error {
	if !a.needsSetup() {
		return nil
	}
	if strings.TrimSpace(a.Cfg.AdminPassword) == "" {
		log.Printf("first run: no admin user yet; open %s in browser to initialize admin account (or set FASTEDA_ADMIN_PASSWORD)", a.Cfg.PublicURL)
		return nil
	}
	if _, _, err := a.bootstrapInitialAdmin(a.Cfg.AdminEmail, "Administrator", a.Cfg.AdminPassword, "Default"); err != nil {
		if errors.Is(err, errAlreadyInitialized) {
			return nil
		}
		return err
	}
	log.Printf("bootstrap admin %s / (password from config)", a.Cfg.AdminEmail)
	return nil
}

func (a *App) audit(tenantID, actorID, action, resType, resID, detail string) {
	_, _ = a.Store.DB.Exec(`INSERT INTO audit_events(id,tenant_id,actor_id,action,resource_type,resource_id,detail,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, uuid.NewString(), tenantID, actorID, action, resType, resID, detail, store.Now())
}

func (a *App) workspaceRoot(workspaceID string) (string, error) {
	var id string
	err := a.Store.DB.QueryRow(`SELECT id FROM nodes WHERE workspace_id=? AND parent_id IS NULL AND status='active'`, workspaceID).Scan(&id)
	return id, err
}

type Perm int

const (
	PermNone Perm = iota
	PermView
	PermEdit
	PermManage
	PermOwner
)

func parsePerm(s string) Perm {
	switch s {
	case "owner":
		return PermOwner
	case "manage", "admin":
		return PermManage
	case "edit", "editor", "member":
		return PermEdit
	case "view", "viewer", "guest":
		return PermView
	default:
		return PermNone
	}
}

func permName(p Perm) string {
	switch p {
	case PermOwner:
		return "owner"
	case PermManage:
		return "manage"
	case PermEdit:
		return "edit"
	case PermView:
		return "view"
	default:
		return "none"
	}
}

func (p Perm) Allows(need Perm) bool { return p >= need }

func workspaceRolePerm(role string) Perm {
	switch role {
	case "owner":
		return PermOwner
	case "admin":
		return PermManage
	case "editor", "member":
		return PermEdit
	case "viewer", "guest":
		return PermView
	default:
		return PermNone
	}
}

func normalizeWorkspaceRole(role string) string {
	switch role {
	case "owner", "admin", "editor", "viewer":
		return role
	case "member":
		return "editor"
	case "guest":
		return "viewer"
	default:
		return ""
	}
}

func (a *App) effectivePerm(tenantID, userID, nodeID string, share *shareCtx) (Perm, bool, error) {
	allowDownload := true
	if share != nil {
		if share.Invalid || share.TenantID == "" || share.TenantID != tenantID || share.NodeID == "" {
			return PermNone, false, errString("forbidden")
		}
		var nodeTenant, nodeStatus string
		if err := a.Store.DB.QueryRow(`SELECT tenant_id, status FROM nodes WHERE id=?`, nodeID).Scan(&nodeTenant, &nodeStatus); err != nil {
			return PermNone, false, err
		}
		if nodeTenant != tenantID || nodeStatus != "active" {
			return PermNone, false, errString("forbidden")
		}
		if nodeID != share.NodeID && !a.isDescendantInTenant(tenantID, share.NodeID, nodeID) {
			return PermNone, false, errString("forbidden")
		}
		p := parsePerm(share.Permission)
		return p, share.AllowDownload, nil
	}
	// walk ancestors until inherit break
	cur := nodeID
	var best Perm = PermNone
	visited := 0
	for cur != "" && visited < 64 {
		visited++
		var inherit int
		var parent sql.NullString
		var ad sql.NullInt64
		err := a.Store.DB.QueryRow(`SELECT inherit_acl, parent_id, allow_download FROM nodes WHERE id=? AND tenant_id=?`, cur, tenantID).
			Scan(&inherit, &parent, &ad)
		if err != nil {
			return PermNone, false, err
		}
		if ad.Valid {
			allowDownload = ad.Int64 == 1
		}
		rows, err := a.Store.DB.Query(`SELECT permission FROM acl_entries WHERE node_id=? AND principal_type='user' AND principal_id=?`, cur, userID)
		if err != nil {
			return PermNone, false, err
		}
		for rows.Next() {
			var ps string
			_ = rows.Scan(&ps)
			if p := parsePerm(ps); p > best {
				best = p
			}
		}
		rows.Close()
		// workspace role fallback on root
		if !parent.Valid {
			var role string
			_ = a.Store.DB.QueryRow(`SELECT wm.role FROM workspace_members wm JOIN nodes n ON n.workspace_id=wm.workspace_id WHERE n.id=? AND wm.user_id=?`, cur, userID).Scan(&role)
			if p := workspaceRolePerm(role); p > best {
				best = p
			}
		}
		if inherit == 0 {
			break
		}
		if parent.Valid {
			cur = parent.String
		} else {
			break
		}
	}
	return best, allowDownload, nil
}

type shareCtx struct {
	ID            string
	TenantID      string
	NodeID        string
	Permission    string
	AllowDownload bool
	Invalid       bool
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(mustJSON(v)))
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func mustJSON(v any) []byte {
	b, err := jsonMarshal(v)
	if err != nil {
		return []byte(`{"error":"encode"}`)
	}
	return b
}

func (a *App) Handler() http.Handler { return a.routes() }

func (a *App) Run() error {
	a.netMu.Lock()
	s := a.settings
	a.netMu.Unlock()
	g, err := openListeners(s, a.Handler(), a.acmeCacheDir())
	if err != nil {
		return err
	}
	g.serve()
	a.netMu.Lock()
	a.net = g
	a.netMu.Unlock()
	log.Printf("Fasteda Drive listening on %s (public %s)", s.listenSummary(), a.Cfg.PublicURL)
	select {}
}

func (a *App) Doctor() error {
	checks := []struct {
		name string
		fn   func() error
	}{
		{"jwt_secret", func() error {
			return a.Cfg.Validate()
		}},
		{"database", func() error {
			return a.Store.DB.Ping()
		}},
		{"blobs_writable", func() error {
			h := authutil.SHA256Hex("doctorcheck")
			p, err := a.Store.SafeBlobPath(h)
			if err != nil {
				return err
			}
			if err := a.Store.EnsureBlobDir(h); err != nil {
				return err
			}
			if err := writeFile(p, []byte("ok")); err != nil {
				return err
			}
			_ = os.Remove(p)
			return nil
		}},
		{"admin_exists", func() error {
			var id string
			return a.Store.DB.QueryRow(`SELECT id FROM users WHERE email=?`, a.Cfg.AdminEmail).Scan(&id)
		}},
		{"pdf_preview_pdftoppm", func() error {
			_, err := findPDFToPPM()
			return err
		}},
	}
	fmt.Printf("[INFO] Fasteda Drive %s\n", version.String())
	if a.Cfg.MockDirectoryEnable {
		fmt.Println("[WARN] mock_directory: FASTEDA_MOCK_DIRECTORY 已开启（仅供演示，内置 ad.user / ipa.user）。生产环境请关闭。")
	}
	if a.Cfg.Office.Provider == "builtin" {
		if a.officeRuntimeDir() == "" {
			fmt.Println("[WARN] office_runtime: 未找到内置 Office 运行时（office-runtime），Word/Excel/PPT 在线编辑不可用；完整安装包已内置。")
		}
	}
	var failed int
	for _, c := range checks {
		if err := c.fn(); err != nil {
			fmt.Printf("[FAIL] %s: %v\n", c.name, err)
			failed++
		} else {
			fmt.Printf("[OK]   %s\n", c.name)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	fmt.Println("doctor: all green")
	return nil
}
