package store

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Multiple storage locations.
//
// Blobs stay content-addressed (aa/bb/<sha256>) but live under the root of the storage
// location a workspace was created on. Writes always go to the workspace's own location;
// reads look the hash up across all known locations, so a copy/move/share between spaces
// on different locations keeps working.

const (
	// BuiltinStorageID is the always-present location that lives in the server data dir.
	BuiltinStorageID = "default"
	storageMarker    = ".fasteda-storage-id"
)

type storageRoot struct {
	ID   string
	Root string // directory that contains "blobs/"
}

type StorageLocation struct {
	ID        string
	TenantID  string // "" for the built-in location
	Name      string
	Kind      string
	RootPath  string
	Note      string
	Enabled   bool
	Builtin   bool
	CreatedAt string
}

func (s *Store) migrateStorage() error {
	if _, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS storage_locations (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		kind TEXT NOT NULL DEFAULT 'local',
		root_path TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		created_at TEXT NOT NULL
	)`); err != nil {
		return err
	}
	_, _ = s.DB.Exec(`ALTER TABLE workspaces ADD COLUMN storage_id TEXT NOT NULL DEFAULT 'default'`)
	_, _ = s.DB.Exec(`ALTER TABLE tenants ADD COLUMN default_storage_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.DB.Exec(`INSERT OR IGNORE INTO storage_locations(id,tenant_id,name,kind,root_path,note,enabled,created_at)
		VALUES('default','','默认存储（服务器数据目录）','local','','内置位置，不可删除',1,?)`, Now())
	return s.RefreshStorage()
}

// RefreshStorage reloads the location list used for blob lookups. Call after any change.
func (s *Store) RefreshStorage() error {
	rows, err := s.DB.Query(`SELECT id,root_path FROM storage_locations WHERE kind='local' ORDER BY CASE id WHEN 'default' THEN 0 ELSE 1 END, created_at`)
	if err != nil {
		return err
	}
	defer rows.Close()
	roots := []storageRoot{{ID: BuiltinStorageID, Root: s.DataDir}}
	for rows.Next() {
		var id, root string
		if err := rows.Scan(&id, &root); err != nil {
			continue
		}
		if id == BuiltinStorageID || root == "" {
			continue
		}
		roots = append(roots, storageRoot{ID: id, Root: root})
	}
	s.storMu.Lock()
	s.roots = roots
	s.storMu.Unlock()
	return nil
}

func (s *Store) rootOf(id string) (string, bool) {
	s.storMu.RLock()
	defer s.storMu.RUnlock()
	for _, r := range s.roots {
		if r.ID == id {
			return r.Root, true
		}
	}
	return "", false
}

func blobRel(root, hash string) string {
	return filepath.Join(root, "blobs", hash[:2], hash[2:4], hash)
}

// SafeBlobPath validates the hash and returns the path of an existing copy of the blob
// (searching every storage location). If it does not exist anywhere, the built-in path is returned.
func (s *Store) SafeBlobPath(hash string) (string, error) {
	if !IsValidBlobHash(hash) {
		return "", fmt.Errorf("invalid content hash")
	}
	s.storMu.RLock()
	roots := s.roots
	s.storMu.RUnlock()
	for _, r := range roots {
		p := blobRel(r.Root, hash)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return blobRel(s.DataDir, hash), nil
}

func (s *Store) BlobPath(hash string) string {
	p, err := s.SafeBlobPath(hash)
	if err != nil {
		return ""
	}
	return p
}

// EnsureBlobDir creates the directory of the built-in location for hash (used by health checks).
func (s *Store) EnsureBlobDir(hash string) error {
	if !IsValidBlobHash(hash) {
		return fmt.Errorf("invalid content hash")
	}
	return os.MkdirAll(filepath.Dir(blobRel(s.DataDir, hash)), 0o755)
}

// WorkspaceStorage returns the storage location id a workspace writes to.
func (s *Store) WorkspaceStorage(workspaceID string) string {
	var id string
	if err := s.DB.QueryRow(`SELECT COALESCE(storage_id,'default') FROM workspaces WHERE id=?`, workspaceID).Scan(&id); err != nil || id == "" {
		return BuiltinStorageID
	}
	return id
}

// storageWriteDir verifies the location is online (marker file present) and returns its blob path for hash.
func (s *Store) storageWritePath(storageID, hash string) (string, error) {
	if !IsValidBlobHash(hash) {
		return "", fmt.Errorf("invalid content hash")
	}
	root, ok := s.rootOf(storageID)
	if !ok {
		return "", fmt.Errorf("storage location %q not found", storageID)
	}
	if storageID != BuiltinStorageID {
		b, err := os.ReadFile(filepath.Join(root, storageMarker))
		if err != nil || strings.TrimSpace(string(b)) != storageID {
			return "", fmt.Errorf("storage location offline or not mounted: %s", root)
		}
	}
	return blobRel(root, hash), nil
}

// WriteBlob stores data in the given location (no-op if that location already has it).
func (s *Store) WriteBlob(storageID, hash string, data []byte) error {
	dst, err := s.storageWritePath(storageID, hash)
	if err != nil {
		return err
	}
	if st, err := os.Stat(dst); err == nil && !st.IsDir() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp_*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		if werr != nil {
			return werr
		}
		if serr != nil {
			return serr
		}
		return cerr
	}
	_ = os.Chmod(tmp.Name(), 0o644)
	if err := os.Rename(tmp.Name(), dst); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// PublishBlobFile moves a verified temp file into the given location. It falls back to a
// copy when the temp file lives on another filesystem. The temp file is always consumed.
func (s *Store) PublishBlobFile(storageID, tmpPath, hash string) error {
	defer os.Remove(tmpPath)
	dst, err := s.storageWritePath(storageID, hash)
	if err != nil {
		return err
	}
	if st, err := os.Stat(dst); err == nil && !st.IsDir() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err == nil {
		return nil
	}
	// cross-device: copy next to the destination, then rename atomically
	in, err := os.Open(tmpPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".tmp_*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(out.Name())
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(out.Name())
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(out.Name())
		return err
	}
	_ = os.Chmod(out.Name(), 0o644)
	if err := os.Rename(out.Name(), dst); err != nil {
		_ = os.Remove(out.Name())
		return err
	}
	return nil
}

// InitStorageRoot prepares dir as a storage location root and writes the ownership marker.
func InitStorageRoot(dir, id string) error {
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0o755); err != nil {
		return err
	}
	probe := filepath.Join(dir, ".probe_"+id)
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return fmt.Errorf("directory is not writable: %w", err)
	}
	_ = os.Remove(probe)
	return os.WriteFile(filepath.Join(dir, storageMarker), []byte(id), 0o644)
}

// StorageOnline reports whether the location can currently be written.
func (s *Store) StorageOnline(id string) bool {
	root, ok := s.rootOf(id)
	if !ok {
		return false
	}
	if id == BuiltinStorageID {
		_, err := os.Stat(filepath.Join(root, "blobs"))
		return err == nil
	}
	b, err := os.ReadFile(filepath.Join(root, storageMarker))
	return err == nil && strings.TrimSpace(string(b)) == id
}

// StorageRootPath returns the filesystem root of a location.
func (s *Store) StorageRootPath(id string) string {
	r, _ := s.rootOf(id)
	return r
}
