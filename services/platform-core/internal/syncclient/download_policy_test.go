package syncclient

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestRemoteNodeDownloadFlagDefaultsToAllowedForOldServers(t *testing.T) {
	var old RemoteNode
	if err := json.Unmarshal([]byte(`{"id":"a","name":"x.md","type":"file"}`), &old); err != nil {
		t.Fatal(err)
	}
	if !old.DownloadAllowed() {
		t.Fatal("missing flag (old server) must keep the previous behaviour")
	}
	var no RemoteNode
	_ = json.Unmarshal([]byte(`{"id":"a","name":"x.md","type":"file","allow_download":false}`), &no)
	if no.DownloadAllowed() {
		t.Fatal("allow_download=false must block local copies")
	}
}

func TestWebOnlyStubCannotBeHydratedOrFreed(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{ServerURL: "http://127.0.0.1:1", LocalDir: dir, IntervalSec: 60}
	e := NewEngine(filepath.Join(dir, "cfg.json"), filepath.Join(dir, "state.json"), cfg)
	abs := filepath.Join(dir, "secret.md")
	if err := writePlaceholder(abs, placeholderFile{NodeID: "n1", Name: "secret.md", Hash: "h", Size: 3, WebOnly: true}); err != nil {
		t.Fatal(err)
	}
	ph, err := readPlaceholder(abs + PlaceholderSuffix)
	if err != nil || !ph.WebOnly {
		t.Fatalf("web-only flag must round-trip: %+v %v", ph, err)
	}
	// 不会发起任何下载请求（没有配置服务器也能返回）
	if _, err := e.Hydrate("secret.md"); !errors.Is(err, ErrWebOnly) {
		t.Fatalf("hydrate must refuse web-only stubs: %v", err)
	}
	e.state.Files["secret.md"] = SyncEntry{NodeID: "n1", Hash: "h", Size: 3, Placeholder: true, WebOnly: true}
	if err := e.Free("secret.md"); !errors.Is(err, ErrWebOnly) {
		t.Fatalf("free must refuse web-only entries: %v", err)
	}
}
