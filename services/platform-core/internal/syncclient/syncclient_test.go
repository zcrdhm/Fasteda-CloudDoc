package syncclient

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memStore struct{ m map[string]string }

func (s *memStore) Name() string { return "keyring" }
func (s *memStore) Save(a, t string) error {
	s.m[a] = t
	return nil
}
func (s *memStore) Load(a string) (string, error) {
	if v, ok := s.m[a]; ok {
		return v, nil
	}
	return "", errors.New("not found")
}
func (s *memStore) Delete(a string) error {
	delete(s.m, a)
	return nil
}

func TestTokenGoesToKeyringNotFile(t *testing.T) {
	st := &memStore{m: map[string]string{}}
	SetTokenStore(st)
	defer SetTokenStore(nil)
	p := filepath.Join(t.TempDir(), "config.json")
	cfg := &Config{ServerURL: "http://x", UserEmail: "a@b", Token: "SECRET-TOKEN", LocalDir: "/tmp/x", IntervalSec: 60}
	if err := SaveConfig(p, cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "SECRET-TOKEN") {
		t.Fatalf("token leaked into config file: %s", raw)
	}
	loaded, err := LoadConfig(p)
	if err != nil || loaded.Token != "SECRET-TOKEN" {
		t.Fatalf("token not restored from keyring: %v %q", err, loaded.Token)
	}
	ClearToken(loaded)
	if len(st.m) != 0 {
		t.Fatal("ClearToken must delete the keyring entry")
	}
}

func TestLegacyPlaintextTokenIsMigrated(t *testing.T) {
	st := &memStore{m: map[string]string{}}
	SetTokenStore(st)
	defer SetTokenStore(nil)
	p := filepath.Join(t.TempDir(), "config.json")
	legacy := `{"server_url":"http://x","token":"OLD","user_email":"a@b","local_dir":"/tmp/x","interval_sec":15}`
	_ = os.WriteFile(p, []byte(legacy), 0o600)
	cfg, err := LoadConfig(p)
	if err != nil || cfg.Token != "OLD" {
		t.Fatalf("load: %v %q", err, cfg.Token)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "OLD") {
		t.Fatalf("legacy token still in file after migration: %s", raw)
	}
	if len(st.m) != 1 {
		t.Fatal("token not stored in keyring")
	}
}

func TestFileFallbackWhenNoKeyring(t *testing.T) {
	SetTokenStore(noTokenStore{})
	defer SetTokenStore(nil)
	p := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(p, &Config{ServerURL: "http://x", Token: "T", UserEmail: "a@b", LocalDir: "/tmp/x"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("config must be 0600, got %v", st.Mode().Perm())
	}
	cfg, _ := LoadConfig(p)
	if cfg.Token != "T" || cfg.TokenStorage != "file" {
		t.Fatalf("fallback broken: %+v", cfg)
	}
}

func TestIgnorer(t *testing.T) {
	ig := NewIgnorer([]string{"*.log", "build/", "/docs/draft*", "# c"}, "secret*\n!keep\n")
	cases := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"a.log", false, true}, {"x/y/a.log", false, true}, {"build", true, true}, {"build/out.o", false, true},
		{"build", false, false}, {"docs/draft1.txt", false, true}, {"other/docs/draft1.txt", false, false},
		{"secret.txt", false, true}, {"ok.txt", false, false}, {".hidden", false, true}, {"a/.git/config", false, true},
		{"~$tmp.docx", false, true}, {"Thumbs.db", false, true}, {"x.part", false, true}, {"fine/ok.md", false, false},
	}
	for _, c := range cases {
		if got := ig.Match(c.rel, c.isDir); got != c.want {
			t.Errorf("Match(%q,%v)=%v want %v", c.rel, c.isDir, got, c.want)
		}
	}
}

func TestPathExcluded(t *testing.T) {
	ex := []string{"a/b", "/c/"}
	for rel, want := range map[string]bool{"a/b": true, "a/b/x": true, "a/bc": false, "a": false, "c/d": true, "cc": false} {
		if got := pathExcluded(rel, ex); got != want {
			t.Errorf("pathExcluded(%q)=%v want %v", rel, got, want)
		}
	}
}
