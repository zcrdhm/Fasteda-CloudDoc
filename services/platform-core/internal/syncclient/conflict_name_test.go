package syncclient

import "testing"

func TestNumberedName(t *testing.T) {
	cases := []struct {
		name string
		n    int
		want string
	}{
		{"aaa.doc", 1, "aaa_1.doc"},
		{"README", 1, "README_1"},
		{".env", 2, ".env_2"},
		{"archive.tar.gz", 1, "archive.tar_1.gz"},
		{"中文.txt", 1, "中文_1.txt"},
	}
	for _, c := range cases {
		if got := numberedName(c.name, c.n); got != c.want {
			t.Fatalf("numberedName(%q,%d)=%q want %q", c.name, c.n, got, c.want)
		}
	}
}

func TestConflictRelSkipsTakenNames(t *testing.T) {
	r := &run{
		cfg:    Config{LocalDir: t.TempDir()},
		rfiles: map[string]RemoteNode{"docs/aaa_1.doc": {}},
		st:     &SyncState{Files: map[string]SyncEntry{"docs/aaa_2.doc": {}}},
	}
	if got := r.conflictRel("docs/aaa.doc", map[string]bool{}); got != "docs/aaa_3.doc" {
		t.Fatalf("want docs/aaa_3.doc, got %q", got)
	}
	if got := r.conflictRel("docs/aaa.doc", map[string]bool{"docs/aaa_3.doc": true}); got != "docs/aaa_4.doc" {
		t.Fatalf("tried names must be skipped, got %q", got)
	}
}
