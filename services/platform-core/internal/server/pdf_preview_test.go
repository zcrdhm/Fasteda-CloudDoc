package server_test

import (
	"bytes"
	"image/png"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPDFBuiltinPreview(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm not installed")
	}
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "pdf", "kind": "team"})
	root := ws["root_id"].(string)

	pdf := minimalPDF()
	id := uploadFile(t, base, adm, root, "demo.pdf", pdf)

	code, pv, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/preview", adm, nil)
	if code != 200 {
		t.Fatalf("preview: %d %v", code, pv)
	}
	if pv["kind"] != "pdf" || pv["viewer"] != "pages" {
		t.Fatalf("expected pages viewer, got %v", pv)
	}
	if pv["url"] != nil {
		t.Fatalf("preview must not expose raw PDF url: %v", pv["url"])
	}
	pages, _ := pv["pages"].(float64)
	if pages < 1 {
		t.Fatalf("pages: %v msg=%v", pv["pages"], pv["message"])
	}
	if pv["allow_download"] != true {
		t.Fatalf("allow_download: %v", pv["allow_download"])
	}
	pageURL := base + "/api/v1/nodes/" + id + "/pdf/pages/1"
	c, body, h := rawGet(t, pageURL, adm)
	if c != 200 || h.Get("Content-Type") != "image/png" {
		t.Fatalf("page1: %d %s %q", c, h.Get("Content-Type"), body[:min(80, len(body))])
	}
	if _, err := png.Decode(bytes.NewReader(body)); err != nil {
		t.Fatalf("not png: %v", err)
	}
	if c, _, _ := rawGet(t, base+"/api/v1/nodes/"+id+"/pdf/pages/999", adm); c != 404 {
		t.Fatalf("out of range: %d", c)
	}
	if c, _, _ := rawGet(t, pageURL, ""); c != 401 {
		t.Fatalf("anon page: %d", c)
	}

	// 禁止下载：预览仍可用，download 403
	if code, out, _ := doJSON(t, "PUT", base+"/api/v1/nodes/"+id+"/acl", adm, map[string]any{"allow_download": false}); code != 200 {
		t.Fatalf("set allow_download=false: %d %v", code, out)
	}
	code, pv, _ = doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/preview", adm, nil)
	if code != 200 || pv["viewer"] != "pages" {
		t.Fatalf("preview after deny download: %d %v", code, pv)
	}
	if pv["allow_download"] != false {
		t.Fatalf("expected allow_download=false, got %v", pv["allow_download"])
	}
	if c, _, _ := rawGet(t, base+"/api/v1/nodes/"+id+"/pdf/pages/1", adm); c != 200 {
		t.Fatalf("page still viewable: %d", c)
	}
	if code, _, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/download", adm, nil); code != 403 {
		t.Fatalf("download must be forbidden: %d", code)
	}

	// 启用水印后，预览页应带 X-Fasteda-Watermarked
	if code, out, _ := doJSON(t, "PUT", base+"/api/v1/policies", adm, map[string]any{
		"watermark_enabled":    true,
		"watermark_text":       "ACME {email}",
		"watermark_on_preview": true,
		"watermark_opacity":    0.2,
	}); code != 200 {
		t.Fatalf("policy: %d %v", code, out)
	}
	c, body, h = rawGet(t, pageURL, adm)
	if c != 200 || h.Get("X-Fasteda-Watermarked") != "1" {
		t.Fatalf("expected baked watermark header: %d %v", c, h)
	}
	if !bytes.Contains(body, []byte("PNG")) && len(body) < 100 {
		t.Fatalf("watermarked page too small")
	}

	// 缓存目录应落在 DataDir
	entries, _ := filepath.Glob(filepath.Join(cfg.DataDir, "cache", "pdf-preview", "*", "pages.txt"))
	if len(entries) == 0 {
		t.Fatalf("expected pdf cache under data dir")
	}
}

func minimalPDF() []byte {
	// 一页的最小合成 PDF（xref 偏移不精确，poppler 会自动修复）。
	return []byte("%PDF-1.4\n1 0 obj<< /Type /Catalog /Pages 2 0 R >>endobj\n2 0 obj<< /Type /Pages /Kids [3 0 R] /Count 1 >>endobj\n3 0 obj<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 144] /Contents 4 0 R /Resources<< /Font<< /F1 5 0 R >> >> >>endobj\n4 0 obj<< /Length 44 >>stream\nBT /F1 24 Tf 50 70 Td (Hello PDF) Tj ET\nendstream\nendobj\n5 0 obj<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>endobj\nxref\n0 6\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \n0000000266 00000 n \n0000000361 00000 n \ntrailer<< /Size 6 /Root 1 0 R >>\nstartxref\n434\n%%EOF\n")
}
