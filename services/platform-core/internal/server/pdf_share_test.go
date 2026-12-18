package server_test

import (
	"os/exec"
	"testing"
)

// 只读外链可以取得本文件的 PDF 分页图（外链内嵌预览），取不到其他文件。
func TestPDFSharePagesAccess(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm not installed")
	}
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "pdf-share", "kind": "team"})
	root := ws["root_id"].(string)
	id := uploadFile(t, base, adm, root, "shared.pdf", minimalPDF())
	other := uploadFile(t, base, adm, root, "other.pdf", minimalPDF())

	sh := postJSON(t, base+"/api/v1/nodes/"+id+"/shares", adm, map[string]any{"permission": "view", "allow_download": false, "expire_hours": 24})
	stok := postJSON(t, base+"/api/v1/shares/"+sh["token"].(string)+"/open", "", map[string]any{})["token"].(string)

	if c, _, h := rawGet(t, base+"/api/v1/nodes/"+id+"/pdf/pages/1", stok); c != 200 || h.Get("Content-Type") != "image/png" {
		t.Fatalf("share page 1: %d %s", c, h.Get("Content-Type"))
	}
	if c, _, _ := rawGet(t, base+"/api/v1/nodes/"+other+"/pdf/pages/1", stok); c == 200 {
		t.Fatalf("share token must not read other nodes")
	}
	if c, _, _ := rawGet(t, base+"/api/v1/nodes/"+id+"/download", stok); c != 403 {
		t.Fatalf("view share without download should be 403, got %d", c)
	}
}
