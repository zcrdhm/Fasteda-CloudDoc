package server

import (
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/fasteda/drive/internal/config"
)

func TestServerSettingsValidateAndURL(t *testing.T) {
	if err := (ServerSettings{Host: "127.0.0.1", Port: 80, LetsEncrypt: true}).normalized().validate(); err == nil {
		t.Fatal("letsencrypt without a domain or on port 80 must fail")
	}
	if err := (ServerSettings{Port: 443, Domain: "http://files.example.com", LetsEncrypt: true}).normalized().validate(); err == nil {
		t.Fatal("domain must be a bare hostname")
	}
	s := (ServerSettings{Port: 443, Domain: "Files.Example.com", LetsEncrypt: true, ACMEEmail: "a@b.c"}).normalized()
	if err := s.validate(); err != nil {
		t.Fatal(err)
	}
	if s.Host != "0.0.0.0" {
		t.Fatalf("host %s", s.Host)
	}
	if got := s.publicURL("http://10.0.0.8:18088"); got != "https://files.example.com" {
		t.Fatalf("public url %s", got)
	}
	plain := ServerSettings{Host: "0.0.0.0", Port: 18088}
	if got := plain.publicURL("http://10.1.2.3:9"); got != "http://10.1.2.3:18088" {
		t.Fatalf("preserved host %s", got)
	}
	local := ServerSettings{Host: "127.0.0.1", Port: 18088}
	if got := local.publicURL("http://10.1.2.3:9"); got != "http://127.0.0.1:18088" {
		t.Fatalf("bind host %s", got)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

func TestSwapListenerBindsBeforeDroppingOld(t *testing.T) {
	dir := t.TempDir()
	p1, p2 := freePort(t), freePort(t)
	a := &App{Cfg: config.Config{DataDir: dir, PublicURL: "http://127.0.0.1"}}
	s1 := ServerSettings{Host: "127.0.0.1", Port: p1}
	g, err := openListeners(s1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), dir)
	if err != nil {
		t.Fatal(err)
	}
	g.serve()
	a.net = g
	a.settings = s1
	t.Cleanup(func() {
		a.netMu.Lock()
		cur := a.net
		a.net = nil
		a.netMu.Unlock()
		if cur != nil {
			cur.close()
		}
	})

	s2 := ServerSettings{Host: "127.0.0.1", Port: p2}
	plan, err := a.prepareSwap(s2)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.commit() {
		t.Fatal("changing ports should retire the old listener after the response")
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", p2))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("new port status %d", resp.StatusCode)
	}
	resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/", p1))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p1), 100*time.Millisecond)
		if err != nil {
			return
		}
		_ = c.Close()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("old port %d still accepting", p1)
}
