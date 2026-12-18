package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	DB      *sql.DB
	DataDir string

	storMu sync.RWMutex
	roots  []storageRoot // search order: built-in first
}

func Open(databaseURL, dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "blobs"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "preview"), 0o755); err != nil {
		return nil, err
	}

	dsn := databaseURL
	driver := "sqlite"
	if strings.HasPrefix(databaseURL, "sqlite://") {
		path := strings.TrimPrefix(databaseURL, "sqlite://")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil && filepath.Dir(path) != "." {
			return nil, err
		}
		dsn = path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	} else if strings.HasPrefix(databaseURL, "postgres://") || strings.HasPrefix(databaseURL, "postgresql://") {
		return nil, fmt.Errorf("postgres driver not linked in this build; use sqlite:// for all-in-one")
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(5)
	s := &Store{DB: db, DataDir: dataDir}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS tenants (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  email TEXT NOT NULL,
  display_name TEXT NOT NULL,
  password_hash TEXT NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE(tenant_id, email)
);
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workspaces (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  owner_id TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workspace_members (
  workspace_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  role TEXT NOT NULL,
  PRIMARY KEY(workspace_id, user_id)
);
CREATE TABLE IF NOT EXISTS nodes (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  parent_id TEXT,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  status TEXT NOT NULL,
  current_revision_id TEXT,
  size INTEGER NOT NULL DEFAULT 0,
  content_hash TEXT,
  inherit_acl INTEGER NOT NULL DEFAULT 1,
  allow_download INTEGER,
  scan_status TEXT NOT NULL DEFAULT 'clean',
  created_by TEXT NOT NULL,
  updated_by TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_nodes_unique_name
  ON nodes(tenant_id, parent_id, name) WHERE status='active';
CREATE TABLE IF NOT EXISTS trash_meta (
  node_id TEXT PRIMARY KEY,
  original_parent_id TEXT,
  trashed_at TEXT NOT NULL,
  purge_at TEXT
);
CREATE TABLE IF NOT EXISTS acl_entries (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  principal_type TEXT NOT NULL,
  principal_id TEXT NOT NULL,
  permission TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS revisions (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  blob_key TEXT NOT NULL,
  version_no INTEGER NOT NULL,
  editor_id TEXT NOT NULL,
  message TEXT,
  source TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS share_links (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  node_id TEXT NOT NULL,
  permission TEXT NOT NULL,
  password_hash TEXT,
  expire_at TEXT,
  max_visits INTEGER,
  visit_count INTEGER NOT NULL DEFAULT 0,
  allow_download INTEGER NOT NULL DEFAULT 1,
  revoked INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS upload_sessions (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  parent_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  filename TEXT NOT NULL,
  size INTEGER NOT NULL,
  content_hash TEXT,
  reserved_quota INTEGER NOT NULL,
  status TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS quotas (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  limit_bytes INTEGER NOT NULL,
  used_bytes INTEGER NOT NULL DEFAULT 0,
  reserved_bytes INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id, workspace_id)
);
CREATE TABLE IF NOT EXISTS audit_events (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  actor_id TEXT,
  action TEXT NOT NULL,
  resource_type TEXT,
  resource_id TEXT,
  detail TEXT,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS directory_connectors (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  type TEXT NOT NULL,
  host TEXT NOT NULL,
  port INTEGER NOT NULL,
  use_tls INTEGER NOT NULL DEFAULT 1,
  bind_dn TEXT,
  bind_password TEXT,
  base_dn TEXT NOT NULL,
  user_filter TEXT,
  attr_map_json TEXT,
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS directory_bindings (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  connector_id TEXT NOT NULL,
  directory_subject TEXT NOT NULL,
  directory_username TEXT NOT NULL,
  bound_at TEXT NOT NULL,
  bound_by TEXT NOT NULL,
  UNIQUE(tenant_id, connector_id, directory_subject),
  UNIQUE(tenant_id, user_id, connector_id)
);
CREATE TABLE IF NOT EXISTS office_edit_sessions (
  id TEXT PRIMARY KEY,
  node_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  version_key TEXT NOT NULL,
  permission TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS api_tokens (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL,
  revoked INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS client_pairings (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  code_hash TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used_at TEXT,
  device_name TEXT
);
CREATE TABLE IF NOT EXISTS yjs_docs (
  doc_id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  snapshot BLOB,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tenant_settings (
  tenant_id TEXT PRIMARY KEY,
  watermark_enabled INTEGER NOT NULL DEFAULT 0,
  share_links_enabled INTEGER NOT NULL DEFAULT 1,
  settings_json TEXT
);
CREATE TABLE IF NOT EXISTS workspace_org_grants (
  workspace_id TEXT NOT NULL,
  org_id TEXT NOT NULL,
  role TEXT NOT NULL,
  include_children INTEGER NOT NULL DEFAULT 1,
  created_by TEXT,
  created_at TEXT,
  PRIMARY KEY(workspace_id, org_id)
);
CREATE TABLE IF NOT EXISTS watermark_rules (
  tenant_id TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  node_id TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL,
  text TEXT,
  opacity REAL,
  on_preview INTEGER,
  on_share INTEGER,
  on_download INTEGER,
  updated_by TEXT,
  updated_at TEXT,
  PRIMARY KEY(workspace_id, node_id)
);
CREATE TABLE IF NOT EXISTS favorites (
  user_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY(user_id, node_id)
);
CREATE TABLE IF NOT EXISTS node_access (
  user_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  accessed_at TEXT NOT NULL,
  PRIMARY KEY(user_id, node_id)
);
CREATE TABLE IF NOT EXISTS org_units (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  parent_id TEXT,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS user_org_units (
  user_id TEXT NOT NULL,
  org_unit_id TEXT NOT NULL,
  PRIMARY KEY(user_id, org_unit_id)
);
CREATE TABLE IF NOT EXISTS notifications (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  title TEXT NOT NULL,
  body TEXT,
  resource_type TEXT,
  resource_id TEXT,
  actor_id TEXT,
  read_at TEXT,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notifications_user ON notifications(user_id, created_at DESC);
`
	if _, err := s.DB.Exec(schema); err != nil {
		return err
	}
	// Additive migrations (ignore if already applied).
	_, _ = s.DB.Exec(`ALTER TABLE sessions ADD COLUMN user_agent TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE sessions ADD COLUMN ip TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE share_links ADD COLUMN public_token TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE workspaces ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1`)
	_, _ = s.DB.Exec(`ALTER TABLE workspaces ADD COLUMN allow_share_links INTEGER NOT NULL DEFAULT 1`)
	_, _ = s.DB.Exec(`ALTER TABLE workspaces ADD COLUMN default_member_role TEXT NOT NULL DEFAULT 'editor'`)
	_, _ = s.DB.Exec(`ALTER TABLE workspaces ADD COLUMN settings_json TEXT`)
	// 成员角色来源：direct_role=手动授予，org_role=经部门授权自动获得；role=二者取高后的有效角色
	_, _ = s.DB.Exec(`ALTER TABLE workspace_members ADD COLUMN direct_role TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE workspace_members ADD COLUMN org_role TEXT`)
	// default_role=靠「新成员默认角色」进入空间（兜底来源，优先级最低）
	_, _ = s.DB.Exec(`ALTER TABLE workspace_members ADD COLUMN default_role TEXT`)
	_, _ = s.DB.Exec(`UPDATE workspace_members SET direct_role=role WHERE direct_role IS NULL AND org_role IS NULL AND default_role IS NULL`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_text TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_opacity REAL`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_on_preview INTEGER NOT NULL DEFAULT 1`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_on_share INTEGER NOT NULL DEFAULT 1`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_on_download INTEGER NOT NULL DEFAULT 0`)
	// 水印样式：倾斜角度（度，顺时针为正）、横向/纵向间距（px）、字号（px）。NULL = 使用默认值 / 沿用上一级。
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_angle REAL`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_gap_x INTEGER`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_gap_y INTEGER`)
	_, _ = s.DB.Exec(`ALTER TABLE tenant_settings ADD COLUMN watermark_font_size INTEGER`)
	_, _ = s.DB.Exec(`ALTER TABLE watermark_rules ADD COLUMN angle REAL`)
	_, _ = s.DB.Exec(`ALTER TABLE watermark_rules ADD COLUMN gap_x INTEGER`)
	_, _ = s.DB.Exec(`ALTER TABLE watermark_rules ADD COLUMN gap_y INTEGER`)
	_, _ = s.DB.Exec(`ALTER TABLE watermark_rules ADD COLUMN font_size INTEGER`)
	_, _ = s.DB.Exec(`ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.DB.Exec(`ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`)
	_, _ = s.DB.Exec(`ALTER TABLE api_tokens ADD COLUMN expires_at TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_connectors ADD COLUMN auto_sync INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_connectors ADD COLUMN sync_interval_min INTEGER NOT NULL DEFAULT 60`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_connectors ADD COLUMN jit_provision INTEGER NOT NULL DEFAULT 1`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_connectors ADD COLUMN last_sync_at TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_connectors ADD COLUMN last_sync_summary TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_connectors ADD COLUMN missing_policy TEXT NOT NULL DEFAULT 'mark'`)
	_, _ = s.DB.Exec(`ALTER TABLE upload_sessions ADD COLUMN conflict TEXT NOT NULL DEFAULT ''`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_bindings ADD COLUMN status TEXT NOT NULL DEFAULT 'active'`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_bindings ADD COLUMN source TEXT NOT NULL DEFAULT 'sync'`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_bindings ADD COLUMN last_seen_at TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_bindings ADD COLUMN seen_run TEXT`)
	_, _ = s.DB.Exec(`ALTER TABLE directory_bindings ADD COLUMN auto_disabled INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.DB.Exec(`UPDATE users SET role='admin' WHERE role='user' AND id IN (
		SELECT u1.id FROM users u1 WHERE NOT EXISTS (
			SELECT 1 FROM users u2 WHERE u2.tenant_id=u1.tenant_id AND (u2.created_at < u1.created_at OR (u2.created_at = u1.created_at AND u2.id < u1.id))
		)
	)`)
	_, _ = s.DB.Exec(`UPDATE tenant_settings SET watermark_text='{display_name} {email}' WHERE watermark_text IS NULL OR watermark_text=''`)
	_, _ = s.DB.Exec(`UPDATE tenant_settings SET watermark_opacity=0.12 WHERE watermark_opacity IS NULL OR watermark_opacity=0`)
	_, _ = s.DB.Exec(`UPDATE workspaces SET kind='personal' WHERE kind='' OR kind IS NULL`)
	_, _ = s.DB.Exec(`UPDATE workspaces SET kind='team' WHERE kind='team'`)
	if err := s.migrateStorage(); err != nil {
		return err
	}
	return nil
}

func Now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func IsValidBlobHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
