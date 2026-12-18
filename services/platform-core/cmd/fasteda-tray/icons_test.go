package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestTrayIconsRender(t *testing.T) {
	dump := os.Getenv("FASTEDA_ICON_DUMP")
	for _, st := range []string{"idle", "syncing", "paused", "error", "unconfigured"} {
		for f := 0; f < syncFrames; f++ {
			b := trayIcon(st, f)
			if st == "syncing" || f == 0 {
				img, err := png.Decode(bytes.NewReader(b))
				if err != nil {
					t.Fatalf("%s/%d: %v", st, f, err)
				}
				if img.Bounds().Dx() != iconSize {
					t.Fatalf("bad size")
				}
				if dump != "" && (f == 0 || f == 2) {
					_ = os.WriteFile(filepath.Join(dump, st+"-"+string(rune('0'+f))+".png"), b, 0o644)
				}
			}
		}
	}
	if ico := icoWrap(trayIcon("idle", 0)); !bytes.HasPrefix(ico, []byte{0, 0, 1, 0, 1, 0}) {
		t.Fatal("bad ICO header")
	}
}
