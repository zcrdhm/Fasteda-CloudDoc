package syncclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDocFamily(t *testing.T) {
	cases := map[string]string{
		"a.docx": "word", "b.XLSX": "sheet", "c.ppt": "slide",
		"d.wps": "word", "e.et": "sheet", "f.dps": "slide",
		"g.pdf": "", "h.txt": "",
	}
	for name, want := range cases {
		if got := docFamily(name); got != want {
			t.Fatalf("docFamily(%s)=%q want %q", name, got, want)
		}
	}
}

func TestFindEditorPrefersWPSThenOffice(t *testing.T) {
	dir := t.TempDir()
	wps := filepath.Join(dir, "wps")
	word := filepath.Join(dir, "WINWORD.EXE")
	if err := os.WriteFile(wps, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(word, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := editorSpecs
	editorSpecs = []editorSpec{
		{Family: "word", Label: "WPS 文字", Cands: []editorCand{{Path: wps}}},
		{Family: "word", Label: "Microsoft Word", Cands: []editorCand{{Path: word}}},
	}
	t.Cleanup(func() { editorSpecs = old })

	exe, _, label, ok := findEditor("word")
	if !ok || label != "WPS 文字" || exe != wps {
		t.Fatalf("want WPS, got ok=%v label=%s exe=%s", ok, label, exe)
	}
	if err := os.Remove(wps); err != nil {
		t.Fatal(err)
	}
	exe, _, label, ok = findEditor("word")
	if !ok || label != "Microsoft Word" || exe != word {
		t.Fatalf("want Word after WPS is gone, got ok=%v label=%s exe=%s", ok, label, exe)
	}
}

func TestOpenInLocalEditorLaunchesMatch(t *testing.T) {
	dir := t.TempDir()
	et := filepath.Join(dir, "et")
	if err := os.WriteFile(et, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "预算.xlsx")
	if err := os.WriteFile(doc, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldS, oldStart := editorSpecs, startCommand
	editorSpecs = []editorSpec{{Family: "sheet", Label: "WPS 表格", Cands: []editorCand{{Path: et}}}}
	var gotName string
	var gotArgs []string
	startCommand = func(name string, args ...string) error {
		gotName = name
		gotArgs = append([]string{}, args...)
		return nil
	}
	t.Cleanup(func() { editorSpecs, startCommand = oldS, oldStart })
	label, err := OpenInLocalEditor(doc)
	if err != nil || label != "WPS 表格" || gotName != et || len(gotArgs) != 1 || gotArgs[0] != doc {
		t.Fatalf("label=%s err=%v name=%s args=%v", label, err, gotName, gotArgs)
	}
}

func TestOpenLocalByNode(t *testing.T) {
	var downloads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/nodes/n1/download":
			downloads++
			_ = json.NewEncoder(w).Encode(map[string]string{"url": "/blob"})
		case "/blob":
			_, _ = w.Write([]byte("v1"))
		case "/api/v1/nodes/secret/download":
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"download not allowed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	local := filepath.Join(dir, "已有.docx")
	if err := os.WriteFile(local, []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := SyncState{Files: map[string]SyncEntry{
		"已有.docx": {NodeID: "have", Hash: "h", Size: 5},
	}}
	raw, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{ServerURL: srv.URL, Token: "tok", LocalDir: dir, RootID: "root", IntervalSec: 60}
	e := NewEngine(filepath.Join(dir, "cfg.json"), filepath.Join(dir, "state.json"), cfg)

	oldS, oldStart := editorSpecs, startCommand
	editor := filepath.Join(dir, "wps")
	if err := os.WriteFile(editor, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	editorSpecs = []editorSpec{{Family: "word", Label: "WPS 文字", Cands: []editorCand{{Path: editor}}}}
	var opened string
	startCommand = func(name string, args ...string) error {
		opened = args[len(args)-1]
		return nil
	}
	t.Cleanup(func() { editorSpecs, startCommand = oldS, oldStart })

	app, err := e.OpenLocalByNode("have", "已有.docx", "已有.docx")
	if err != nil || app != "WPS 文字" || opened != local || downloads != 0 {
		t.Fatalf("synced file should open in place: app=%s err=%v opened=%s downloads=%d", app, err, opened, downloads)
	}

	app, err = e.OpenLocalByNode("n1", "新文件.docx", "")
	if err != nil || app != "WPS 文字" || downloads != 1 {
		t.Fatalf("missing file should download once: app=%s err=%v downloads=%d", app, err, downloads)
	}
	cached := filepath.Join(dir, ".fasteda-open", "n1", "新文件.docx")
	b, err := os.ReadFile(cached)
	if err != nil || string(b) != "v1" || opened != cached {
		t.Fatalf("cache: err=%v body=%q opened=%s", err, b, opened)
	}

	if _, err = e.OpenLocalByNode("secret", "机密.docx", ""); !errors.Is(err, ErrWebOnly) {
		t.Fatalf("forbidden download must be ErrWebOnly, got %v", err)
	}
}
