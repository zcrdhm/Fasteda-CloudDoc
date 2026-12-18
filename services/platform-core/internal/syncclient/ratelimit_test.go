package syncclient

import (
	"bytes"
	"io"
	"testing"
	"time"
)

func TestMigrateBandwidth(t *testing.T) {
	c := &Config{BandwidthKBps: 100}
	c.MigrateBandwidth()
	if c.UploadKBps != 100 || c.DownloadKBps != 100 || c.BandwidthKBps != 0 {
		t.Fatalf("legacy limit not migrated: %+v", c)
	}
	c = &Config{BandwidthKBps: 100, UploadKBps: 50}
	c.MigrateBandwidth()
	if c.UploadKBps != 50 || c.DownloadKBps != 0 {
		t.Fatalf("explicit values must win: %+v", c)
	}
}

func TestSeparateLimiters(t *testing.T) {
	up, down := &RateLimiter{}, &RateLimiter{}
	up.SetKBps(64) // 64 KiB/s, download stays unlimited
	data := make([]byte, 96*1024)

	t0 := time.Now()
	if _, err := io.Copy(io.Discard, throttle(bytes.NewReader(data), down)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 300*time.Millisecond {
		t.Fatalf("unlimited direction was throttled: %v", d)
	}
	t0 = time.Now()
	if _, err := io.Copy(io.Discard, throttle(bytes.NewReader(data), up)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d < 500*time.Millisecond {
		t.Fatalf("limited direction too fast: %v", d)
	}
}
