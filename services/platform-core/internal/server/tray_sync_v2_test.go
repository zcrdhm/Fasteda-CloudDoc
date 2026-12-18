package server_test

import (
	"bytes"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fasteda/drive/internal/syncclient"
)

type syncEnv struct {
	cli      *syncclient.Client
	eng      *syncclient.Engine
	ws       syncclient.Workspace
	localDir string
	cfgPath  string
}

func newSyncEnv(t *testing.T, mod func(*syncclient.Config)) *syncEnv {
	t.Helper()
	syncclient.SetTokenStore(nil)
	_, srv, appCfg := newTestApp(t, nil)
	cli := syncclient.NewClient(srv.URL, "")
	tok, me, err := cli.Login(appCfg.AdminEmail, appCfg.AdminPassword, "test-tray")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	ws := me.Workspaces[0]
	tmp := t.TempDir()
	e := &syncEnv{cli: cli, ws: ws, localDir: filepath.Join(tmp, "Drive"), cfgPath: filepath.Join(tmp, "config.json")}
	cfg := &syncclient.Config{
		ServerURL: srv.URL, Token: tok, UserEmail: appCfg.AdminEmail,
		WorkspaceID: ws.ID, WorkspaceName: ws.Name, RootID: ws.RootID,
		LocalDir: e.localDir, IntervalSec: 600,
	}
	if mod != nil {
		mod(cfg)
	}
	// keep the token store out of the way: tests use the plain file fallback unless they override it
	syncclient.SetTokenStore(noStore{})
	t.Cleanup(func() { syncclient.SetTokenStore(nil) })
	e.eng = syncclient.NewEngine(e.cfgPath, filepath.Join(tmp, "state.json"), cfg)
	return e
}

type noStore struct{}

func (noStore) Name() string                { return "" }
func (noStore) Save(string, string) error   { return errors.New("none") }
func (noStore) Load(string) (string, error) { return "", errors.New("none") }
func (noStore) Delete(string) error         { return nil }

func (e *syncEnv) sync(t *testing.T) {
	t.Helper()
	if err := e.eng.SyncOnce(); err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
}

func (e *syncEnv) write(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(e.localDir, filepath.FromSlash(rel))
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *syncEnv) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(e.localDir, filepath.FromSlash(rel)))
	return err == nil
}

func (e *syncEnv) child(t *testing.T, parentID, name string) (syncclient.RemoteNode, bool) {
	t.Helper()
	items, err := e.cli.ListChildren(parentID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Name == name {
			return it, true
		}
	}
	return syncclient.RemoteNode{}, false
}

// authedClient returns a client for direct API calls with the engine's device token.
func (e *syncEnv) authed() *syncclient.Client {
	return e.eng.Client()
}

type failingPatch struct {
	rt      http.RoundTripper
	okLeft  int32
	patches int32
}

func (f *failingPatch) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPatch {
		atomic.AddInt32(&f.patches, 1)
		if atomic.AddInt32(&f.okLeft, -1) < 0 {
			return nil, errors.New("simulated network drop")
		}
	}
	return f.rt.RoundTrip(r)
}

func TestEmptyFileChunkedResumeAndStamp(t *testing.T) {
	e := newSyncEnv(t, nil)
	cli := e.authed()
	syncclient.RetryBackoff = time.Millisecond
	t.Cleanup(func() { syncclient.RetryBackoff = time.Second })

	// empty file uploads and round-trips
	if _, _, err := cli.UploadBytes(e.ws.RootID, "empty.txt", nil, true); err != nil {
		t.Fatalf("empty upload: %v", err)
	}
	n, ok := e.child(t, e.ws.RootID, "empty.txt")
	if !ok || n.Size != 0 {
		t.Fatalf("empty node missing/size wrong: %+v", n)
	}
	dst := filepath.Join(t.TempDir(), "empty.out")
	if _, sz, err := cli.DownloadFile(n.ID, dst); err != nil || sz != 0 {
		t.Fatalf("download empty: sz=%d err=%v", sz, err)
	}

	// stamp changes when content changes
	s1, err := cli.Stamp(e.ws.ID)
	if err != nil || s1 == "" {
		t.Fatalf("stamp: %q %v", s1, err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, _, err := cli.UploadBytes(e.ws.RootID, "other.txt", []byte("x"), true); err != nil {
		t.Fatal(err)
	}
	if s2, _ := cli.Stamp(e.ws.ID); s2 == s1 {
		t.Fatalf("stamp did not change: %q", s2)
	}

	// chunked upload that is interrupted and then resumed from the server offset
	data := make([]byte, 5000)
	_, _ = rand.Read(data)
	src := filepath.Join(t.TempDir(), "big.bin")
	_ = os.WriteFile(src, data, 0o644)
	cli.ChunkSize = 1000
	fp := &failingPatch{rt: http.DefaultTransport, okLeft: 2}
	cli.Transfer = &http.Client{Transport: fp}
	var saved *syncclient.PendingUpload
	save := func(p *syncclient.PendingUpload) {
		if p != nil {
			saved = p
		}
	}
	if _, _, err := cli.UploadFile(e.ws.RootID, "big.bin", src, "", true, nil, save); err == nil {
		t.Fatal("expected interrupted upload to fail")
	}
	if saved == nil {
		t.Fatal("pending upload was not persisted")
	}
	cli.Transfer = &http.Client{Transport: fp}
	atomic.StoreInt32(&fp.okLeft, 100)
	atomic.StoreInt32(&fp.patches, 0)
	id, _, err := cli.UploadFile(e.ws.RootID, "big.bin", src, "", true, saved, save)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := atomic.LoadInt32(&fp.patches); got != 3 {
		t.Fatalf("resume should only send the 3 remaining chunks, sent %d", got)
	}
	out := filepath.Join(t.TempDir(), "big.out")
	if _, _, err := cli.DownloadFile(id, out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); !bytes.Equal(b, data) {
		t.Fatal("resumed upload content mismatch")
	}
}

func TestSyncEmptyFileAndIgnoreRules(t *testing.T) {
	e := newSyncEnv(t, func(c *syncclient.Config) { c.IgnorePatterns = []string{"*.log", "build/"} })
	e.write(t, "empty.txt", "")
	e.write(t, "note.txt", "hi")
	e.write(t, "debug.log", "noise")
	e.write(t, "build/out.o", "obj")
	e.write(t, ".hidden", "x")
	e.write(t, "sub/.fasteda-ignore", "") // dot files never sync
	e.sync(t)
	cli := e.authed()
	if n, ok := e.child(t, e.ws.RootID, "empty.txt"); !ok || n.Size != 0 {
		t.Fatalf("empty file not synced: %+v ok=%v", n, ok)
	}
	if _, ok := e.child(t, e.ws.RootID, "note.txt"); !ok {
		t.Fatal("note.txt not synced")
	}
	for _, name := range []string{"debug.log", "build", ".hidden"} {
		if _, ok := e.child(t, e.ws.RootID, name); ok {
			t.Fatalf("%s should be ignored", name)
		}
	}
	_ = cli
	// a .fasteda-ignore file in the sync root also works
	e.write(t, ".fasteda-ignore", "secret*\n")
	e.write(t, "secret.txt", "s")
	e.sync(t)
	if _, ok := e.child(t, e.ws.RootID, "secret.txt"); ok {
		t.Fatal(".fasteda-ignore rule was not applied")
	}
}

func TestSyncDetectsMoveRenameBothWays(t *testing.T) {
	e := newSyncEnv(t, nil)
	e.write(t, "a/one.txt", "unique content for move detection 12345")
	e.sync(t)
	aDir, _ := e.child(t, e.ws.RootID, "a")
	orig, ok := e.child(t, aDir.ID, "one.txt")
	if !ok {
		t.Fatal("seed not uploaded")
	}

	// local rename + move -> same cloud node (history & shares preserved)
	_ = os.MkdirAll(filepath.Join(e.localDir, "b"), 0o755)
	if err := os.Rename(filepath.Join(e.localDir, "a", "one.txt"), filepath.Join(e.localDir, "b", "two.txt")); err != nil {
		t.Fatal(err)
	}
	e.sync(t)
	bDir, ok := e.child(t, e.ws.RootID, "b")
	if !ok {
		t.Fatal("folder b missing remotely")
	}
	moved, ok := e.child(t, bDir.ID, "two.txt")
	if !ok || moved.ID != orig.ID {
		t.Fatalf("expected the SAME node to be moved/renamed: orig=%s moved=%+v ok=%v", orig.ID, moved, ok)
	}
	if _, still := e.child(t, aDir.ID, "one.txt"); still {
		t.Fatal("old remote file still present")
	}
	if e.eng.Snapshot().Moved != 1 {
		t.Fatalf("expected 1 move, got %+v", e.eng.Snapshot())
	}

	// remote rename -> local rename (no re-download)
	cli := e.authed()
	if err := cli.RenameNode(orig.ID, "three.txt"); err != nil {
		t.Fatal(err)
	}
	e.sync(t)
	if !e.exists("b/three.txt") || e.exists("b/two.txt") {
		t.Fatalf("remote rename not mirrored locally")
	}
	// remote move -> local move
	if err := cli.MoveNode(orig.ID, aDir.ID); err != nil {
		t.Fatal(err)
	}
	e.sync(t)
	if !e.exists("a/three.txt") || e.exists("b/three.txt") {
		t.Fatalf("remote move not mirrored locally")
	}
	st := e.eng.Snapshot()
	if st.Moved != 3 || st.Downloaded != 0 {
		t.Fatalf("expected 3 moves and no downloads, got %+v", st)
	}
	b, _ := os.ReadFile(filepath.Join(e.localDir, "a", "three.txt"))
	if string(b) != "unique content for move detection 12345" {
		t.Fatalf("content changed: %q", b)
	}
}

func TestSelectiveSync(t *testing.T) {
	e := newSyncEnv(t, func(c *syncclient.Config) { c.ExcludedPaths = []string{"skip"} })
	cli := e.authed()
	keepID, _ := cli.Mkdir(e.ws.RootID, "keep")
	skipID, _ := cli.Mkdir(e.ws.RootID, "skip")
	_, _, _ = cli.UploadBytes(keepID, "k.txt", []byte("keep"), true)
	_, _, _ = cli.UploadBytes(skipID, "s.txt", []byte("skip"), true)
	e.sync(t)
	if !e.exists("keep/k.txt") || e.exists("skip/s.txt") || e.exists("skip") {
		t.Fatalf("selective sync wrong: keep=%v skip=%v", e.exists("keep/k.txt"), e.exists("skip/s.txt"))
	}
	// including it again downloads it
	_ = e.eng.UpdateConfig(func(c *syncclient.Config) { c.ExcludedPaths = nil })
	e.sync(t)
	if !e.exists("skip/s.txt") {
		t.Fatal("skip/s.txt should download after re-including")
	}
	// excluding a synced folder frees the local copy but never deletes it from the cloud
	_ = e.eng.UpdateConfig(func(c *syncclient.Config) { c.ExcludedPaths = []string{"keep"} })
	e.sync(t)
	if e.exists("keep/k.txt") {
		t.Fatal("excluded folder should be removed locally")
	}
	if _, ok := e.child(t, keepID, "k.txt"); !ok {
		t.Fatal("excluding must not delete cloud data")
	}
}

func TestOnDemandPlaceholdersHydrateAndFree(t *testing.T) {
	e := newSyncEnv(t, func(c *syncclient.Config) { c.OnDemand = true })
	cli := e.authed()
	payload := bytes.Repeat([]byte("0123456789"), 300)
	if _, _, err := cli.UploadBytes(e.ws.RootID, "big.bin", payload, true); err != nil {
		t.Fatal(err)
	}
	e.sync(t)
	if e.exists("big.bin") || !e.exists("big.bin"+syncclient.PlaceholderSuffix) {
		t.Fatal("expected only a placeholder for the cloud file")
	}
	if st := e.eng.Snapshot(); st.CloudOnly != 1 || st.Downloaded != 0 {
		t.Fatalf("stats: %+v", st)
	}
	e.sync(t) // stable; must not delete the cloud file
	if _, ok := e.child(t, e.ws.RootID, "big.bin"); !ok {
		t.Fatal("placeholder sync deleted the cloud file")
	}

	p, err := e.eng.Hydrate("big.bin")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(b, payload) {
		t.Fatal("hydrated content mismatch")
	}
	if e.exists("big.bin" + syncclient.PlaceholderSuffix) {
		t.Fatal("stub should be gone after hydrate")
	}
	e.sync(t)
	if _, ok := e.child(t, e.ws.RootID, "big.bin"); !ok {
		t.Fatal("cloud file vanished")
	}

	// modified local copy must not be freed
	e.write(t, "big.bin", "edited")
	if err := e.eng.Free("big.bin"); err == nil {
		t.Fatal("Free should refuse an unsynced local edit")
	}
	e.sync(t) // uploads the edit
	if err := e.eng.Free("big.bin"); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if e.exists("big.bin") || !e.exists("big.bin"+syncclient.PlaceholderSuffix) {
		t.Fatal("free did not restore a placeholder")
	}
	// deleting the stub deletes it from the cloud (to trash), like deleting a file
	_ = os.Remove(filepath.Join(e.localDir, "big.bin"+syncclient.PlaceholderSuffix))
	e.sync(t)
	if _, ok := e.child(t, e.ws.RootID, "big.bin"); ok {
		t.Fatal("deleting the stub should trash the cloud file")
	}
}

func TestWatcherTriggersImmediateSync(t *testing.T) {
	e := newSyncEnv(t, nil)
	e.eng.Start()
	t.Cleanup(e.eng.Stop)
	time.Sleep(1500 * time.Millisecond) // initial pass + watcher up
	e.write(t, "live.txt", "created while running")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := e.child(t, e.ws.RootID, "live.txt"); ok {
			if !e.eng.Snapshot().Watching {
				t.Log("watching flag false (fallback path) but sync happened")
			}
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatal("filesystem event did not trigger a sync within 15s (interval is 600s)")
}

func TestApplyIdentityProtectsOldFolder(t *testing.T) {
	e := newSyncEnv(t, nil)
	e.write(t, "mine.txt", "belongs to account A")
	e.sync(t)
	backup, err := e.eng.ApplyIdentity(func(c *syncclient.Config) { c.WorkspaceName = "other" }, true)
	if err != nil {
		t.Fatal(err)
	}
	if backup == "" || !strings.Contains(backup, ".prev-") {
		t.Fatalf("expected backup dir, got %q", backup)
	}
	if _, err := os.Stat(filepath.Join(backup, "mine.txt")); err != nil {
		t.Fatalf("old content should be preserved in backup: %v", err)
	}
	if e.exists("mine.txt") {
		t.Fatal("old account files must not remain in the sync folder")
	}
}

func TestSyncLoginStateIsDistinguishable(t *testing.T) {
	e := newSyncEnv(t, nil)
	if st := e.eng.Snapshot(); !st.LoggedIn || st.AuthExpired {
		t.Fatalf("fresh login must be logged in: %+v", st)
	}
	e.sync(t)
	if st := e.eng.Snapshot(); !st.LoggedIn || st.AuthExpired || st.State != "idle" {
		t.Fatalf("after a good sync: %+v", st)
	}

	// the server rejects the stored credentials -> expired, not a generic error
	_ = e.eng.UpdateConfig(func(c *syncclient.Config) { c.Token = "revoked-or-wrong-token" })
	if err := e.eng.SyncOnce(); err == nil {
		t.Fatal("sync with a bad token must fail")
	}
	st := e.eng.Snapshot()
	if !st.LoggedIn || !st.AuthExpired || st.State != "error" || !strings.Contains(st.LastError, "登录已失效") {
		t.Fatalf("expired login not reported: %+v", st)
	}

	// logging out is a different state again; and the expired flag does not linger
	_ = e.eng.UpdateConfig(func(c *syncclient.Config) { c.Token = "" })
	st = e.eng.Snapshot()
	if st.LoggedIn || st.AuthExpired || st.State != "unconfigured" {
		t.Fatalf("logged-out state wrong: %+v", st)
	}
}
