package syncclient

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// dirWatcher recursively watches the sync folder (inotify / FSEvents / ReadDirectoryChangesW) and
// calls trigger() once activity settles, so local edits sync within seconds instead of on a timer.
type dirWatcher struct {
	root     string
	w        *fsnotify.Watcher
	skip     func(rel string, isDir bool) bool
	trigger  func()
	debounce time.Duration

	mu     sync.Mutex
	timer  *time.Timer
	closed bool
	failed int // directories that could not be watched (inotify limit etc.)
}

func newDirWatcher(root string, skip func(string, bool) bool, trigger func()) (*dirWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	dw := &dirWatcher{root: root, w: w, skip: skip, trigger: trigger, debounce: 1500 * time.Millisecond}
	dw.addTree(root)
	go dw.loop()
	return dw, nil
}

func (d *dirWatcher) rel(p string) string {
	r, err := filepath.Rel(d.root, p)
	if err != nil || r == "." {
		return ""
	}
	return filepath.ToSlash(r)
}

func (d *dirWatcher) addTree(dir string) {
	_ = filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || !de.IsDir() {
			return nil
		}
		if p != d.root && d.skip(d.rel(p), true) {
			return filepath.SkipDir
		}
		if err := d.w.Add(p); err != nil {
			d.mu.Lock()
			d.failed++
			d.mu.Unlock()
		}
		return nil
	})
}

func (d *dirWatcher) loop() {
	for {
		select {
		case ev, ok := <-d.w.Events:
			if !ok {
				return
			}
			rel := d.rel(ev.Name)
			if rel == "" {
				continue
			}
			isDir := false
			if ev.Op&fsnotify.Create != 0 {
				if st, err := os.Lstat(ev.Name); err == nil && st.IsDir() {
					isDir = true
					d.addTree(ev.Name)
				}
			}
			base := filepath.Base(ev.Name)
			if strings.HasSuffix(base, ".fasteda-tmp") || d.skip(rel, isDir) {
				continue
			}
			d.kick()
		case _, ok := <-d.w.Errors:
			if !ok {
				return
			}
			d.kick() // overflow etc.: reconcile to be safe
		}
	}
}

func (d *dirWatcher) kick() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if d.timer != nil {
		d.timer.Stop()
	}
	d.timer = time.AfterFunc(d.debounce, d.trigger)
}

func (d *dirWatcher) Failed() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failed
}

func (d *dirWatcher) Close() {
	d.mu.Lock()
	d.closed = true
	if d.timer != nil {
		d.timer.Stop()
	}
	d.mu.Unlock()
	_ = d.w.Close()
}
