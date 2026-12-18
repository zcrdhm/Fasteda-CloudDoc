package server_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/config"
)

func TestMultiStorageLocations(t *testing.T) {
	outside := t.TempDir()
	app, srv, cfg := newTestApp(t, nil)
	_, lg, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)

	// paths outside the allowed roots, traversal and the data dir itself are refused
	for _, bad := range []string{"/etc", outside, "../escape", cfg.DataDir, "", filepath.Join(cfg.DataDir, "blobs")} {
		if code, out, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage", adm, map[string]any{"name": "bad", "path": bad}); code != 400 {
			t.Fatalf("path %q should be rejected, got %d %v", bad, code, out)
		}
	}
	// symlink escape inside the allowed root
	root := filepath.Join(cfg.DataDir, "storages")
	_ = os.MkdirAll(root, 0o755)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage", adm, map[string]any{"name": "sym", "path": "link"}); code != 400 {
		t.Fatalf("symlink escape accepted: %d", code)
	}

	code, st, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage", adm, map[string]any{"name": "NAS-1", "path": "nas1"})
	if code != 201 {
		t.Fatalf("create storage: %d %v", code, st)
	}
	sid := st["id"].(string)
	nasRoot := st["path"].(string)
	if code, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage", adm, map[string]any{"name": "NAS-1", "path": "nas2"}); code != 409 {
		t.Fatalf("duplicate name should conflict: %d", code)
	}
	if code, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage", adm, map[string]any{"name": "nested", "path": "nas1/sub"}); code != 400 {
		t.Fatalf("nested location should be refused: %d", code)
	}
	if code, out, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage/"+sid+"/check", adm, map[string]any{}); code != 200 || out["ok"] != true {
		t.Fatalf("check: %d %v", code, out)
	}

	// create spaces on different locations
	mk := func(name, storage string) (string, string) {
		body := map[string]any{"name": name, "kind": "team"}
		if storage != "" {
			body["storage_id"] = storage
		}
		code, out, _ := doJSON(t, "POST", srv.URL+"/api/v1/workspaces", adm, body)
		if code != 201 {
			t.Fatalf("create space %s: %d %v", name, code, out)
		}
		return out["id"].(string), out["root_id"].(string)
	}
	_, nasRootNode := mk("on-nas", sid)
	_, defRootNode := mk("on-default", "")
	if code, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/workspaces", adm, map[string]any{"name": "x", "kind": "team", "storage_id": "nope"}); code != 400 {
		t.Fatalf("unknown storage must be refused: %d", code)
	}

	content := []byte("hello multi storage " + sid)
	hash := authutil.HashBytes(content)
	uploadFile(t, srv.URL, adm, nasRootNode, "a.txt", content)
	if _, err := os.Stat(filepath.Join(nasRoot, "blobs", hash[:2], hash[2:4], hash)); err != nil {
		t.Fatalf("blob must be stored on the NAS location: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "blobs", hash[:2], hash[2:4], hash)); err == nil {
		t.Fatal("blob must NOT be in the default location")
	}
	if got := app.Store.BlobPath(hash); !strings.HasPrefix(got, nasRoot) {
		t.Fatalf("reads must find the blob on the NAS: %s", got)
	}
	// same content into the default space is stored there as well (own copy)
	uploadFile(t, srv.URL, adm, defRootNode, "b.txt", content)
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "blobs", hash[:2], hash[2:4], hash)); err != nil {
		t.Fatalf("default space should keep its own copy: %v", err)
	}

	// listing, in-use deletion and default handling
	_, list, _ := doJSON(t, "GET", srv.URL+"/api/v1/admin/storage", adm, nil)
	var found map[string]any
	for _, it := range list["items"].([]any) {
		if m := it.(map[string]any); m["id"] == sid {
			found = m
		}
	}
	if found == nil || found["space_count"].(float64) != 1 || found["online"] != true {
		t.Fatalf("listing wrong: %v", found)
	}
	if code, _, _ := doJSON(t, "DELETE", srv.URL+"/api/v1/admin/storage/"+sid, adm, nil); code != 409 {
		t.Fatalf("deleting a location in use must fail: %d", code)
	}
	if code, _, _ := doJSON(t, "DELETE", srv.URL+"/api/v1/admin/storage/default", adm, nil); code != 400 {
		t.Fatalf("built-in must not be deletable: %d", code)
	}
	if code, _, _ := doJSON(t, "PUT", srv.URL+"/api/v1/admin/storage/"+sid, adm, map[string]any{"set_default": true}); code != 200 {
		t.Fatalf("set default: %d", code)
	}
	nasDefault, _ := mk("default-now-nas", "")
	_, ws, _ := doJSON(t, "GET", srv.URL+"/api/v1/workspaces", adm, nil)
	for _, it := range ws["items"].([]any) {
		if m := it.(map[string]any); m["id"] == nasDefault && m["storage_id"] != sid {
			t.Fatalf("new space should use the tenant default storage: %v", m)
		}
	}
	if code, _, _ := doJSON(t, "PUT", srv.URL+"/api/v1/admin/storage/"+sid, adm, map[string]any{"enabled": false}); code != 409 {
		t.Fatalf("cannot disable the default location: %d", code)
	}
	doJSON(t, "PUT", srv.URL+"/api/v1/admin/storage/default", adm, map[string]any{"set_default": true})
	if code, _, _ := doJSON(t, "PUT", srv.URL+"/api/v1/admin/storage/"+sid, adm, map[string]any{"enabled": false}); code != 200 {
		t.Fatalf("disable: %d", code)
	}
	if code, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/workspaces", adm, map[string]any{"name": "y", "kind": "team", "storage_id": sid}); code != 400 {
		t.Fatalf("disabled location must not be selectable: %d", code)
	}

	// an offline (unmounted) location refuses writes instead of silently writing to the local disk
	doJSON(t, "PUT", srv.URL+"/api/v1/admin/storage/"+sid, adm, map[string]any{"enabled": true})
	_ = os.Remove(filepath.Join(nasRoot, ".fasteda-storage-id"))
	if err := app.Store.WriteBlob(sid, authutil.HashBytes([]byte("zz")), []byte("zz")); err == nil {
		t.Fatal("write to an offline location must fail")
	}
}

func TestStorageRootsFromConfig(t *testing.T) {
	mnt := t.TempDir()
	_, srv, cfg := newTestApp(t, func(c *config.Config) { c.StorageRoots = []string{mnt} })
	_, lg, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	if code, out, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage", adm, map[string]any{"name": "ssd", "path": filepath.Join(mnt, "ssd")}); code != 201 {
		t.Fatalf("absolute path inside configured root should work: %d %v", code, out)
	}
	// the default <data>/storages root is no longer allowed once roots are configured
	if code, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/storage", adm, map[string]any{"name": "d", "path": filepath.Join(cfg.DataDir, "storages", "x")}); code != 400 {
		t.Fatalf("outside configured roots: %d", code)
	}
}
