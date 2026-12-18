package server

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

type listenSpec struct {
	addr   string
	mode   string // http, https, acme
	domain string
	email  string
}

func (s listenSpec) key() string {
	return s.mode + "|" + s.addr + "|" + s.domain + "|" + s.email
}

func listenerSpecs(s ServerSettings) []listenSpec {
	if s.LetsEncrypt {
		return []listenSpec{
			{addr: ":80", mode: "acme", domain: s.Domain, email: s.ACMEEmail},
			{addr: ":" + strconv.Itoa(s.Port), mode: "https", domain: s.Domain, email: s.ACMEEmail},
		}
	}
	return []listenSpec{{addr: s.bindAddr(), mode: "http"}}
}

type bound struct {
	spec listenSpec
	ln   net.Listener
	srv  *http.Server
}

type listenerGroup struct {
	settings ServerSettings
	items    []bound
	mgr      *autocert.Manager
	handler  http.Handler
}

func newACME(s ServerSettings, cacheDir string) *autocert.Manager {
	return &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(s.Domain),
		Cache:      autocert.DirCache(cacheDir),
		Email:      s.ACMEEmail,
	}
}

func openListeners(s ServerSettings, h http.Handler, cacheDir string) (*listenerGroup, error) {
	g := &listenerGroup{settings: s, handler: h}
	if s.LetsEncrypt {
		if err := os.MkdirAll(cacheDir, 0o700); err != nil {
			return nil, err
		}
		g.mgr = newACME(s, cacheDir)
	}
	var opened []net.Listener
	for _, sp := range listenerSpecs(s) {
		ln, err := net.Listen("tcp", sp.addr)
		if err != nil {
			for _, l := range opened {
				_ = l.Close()
			}
			return nil, fmt.Errorf("无法监听 %s：%v", sp.addr, err)
		}
		opened = append(opened, ln)
		g.items = append(g.items, bound{spec: sp, ln: ln})
	}
	return g, nil
}

func (g *listenerGroup) serve() {
	for i := range g.items {
		g.serveItem(i)
	}
}

func (g *listenerGroup) serveItem(idx int) {
	sp := g.items[idx].spec
	ln := g.items[idx].ln
	srv := &http.Server{
		Handler:           g.handlerFor(sp),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if sp.mode == "https" && g.mgr != nil {
		srv.TLSConfig = g.mgr.TLSConfig()
	}
	g.items[idx].srv = srv
	go func() {
		var err error
		if sp.mode == "https" {
			err = srv.ServeTLS(ln, "", "")
		} else {
			err = srv.Serve(ln)
		}
		if err != nil && err != http.ErrServerClosed {
			log.Printf("listener %s: %v", sp.addr, err)
		}
	}()
}

func (g *listenerGroup) handlerFor(sp listenSpec) http.Handler {
	if sp.mode == "acme" && g.mgr != nil {
		return g.mgr.HTTPHandler(redirectToPublic(g.settings))
	}
	return g.handler
}

func redirectToPublic(s ServerSettings) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, s.publicURL("")+r.URL.RequestURI(), http.StatusFound)
	})
}

func (g *listenerGroup) close() {
	for i := range g.items {
		shutdownBound(&g.items[i])
	}
}

func shutdownBound(b *bound) {
	if b == nil {
		return
	}
	if b.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = b.srv.Shutdown(ctx)
		return
	}
	if b.ln != nil {
		_ = b.ln.Close()
	}
}

type swapPlan struct {
	app      *App
	next     ServerSettings
	old      ServerSettings
	oldURL   string
	oldLn    string
	group    *listenerGroup
	opened   []bound
	keep     []bound
	drop     []bound
	deferred []listenSpec
	cacheDir string
}

func (a *App) prepareSwap(s ServerSettings) (*swapPlan, error) {
	a.netMu.Lock()
	cur := a.net
	a.netMu.Unlock()
	if cur == nil {
		return nil, nil
	}
	plan := &swapPlan{
		app:      a,
		next:     s,
		old:      cur.settings,
		oldURL:   a.Cfg.PublicURL,
		oldLn:    a.Cfg.Listen,
		cacheDir: a.acmeCacheDir(),
	}
	byKey := map[string]bound{}
	for _, it := range cur.items {
		byKey[it.spec.key()] = it
	}
	keepKey := map[string]bool{}
	var fresh []listenSpec
	for _, sp := range listenerSpecs(s) {
		if b, ok := byKey[sp.key()]; ok {
			plan.keep = append(plan.keep, b)
			keepKey[sp.key()] = true
			continue
		}
		fresh = append(fresh, sp)
	}
	for _, it := range cur.items {
		if !keepKey[it.spec.key()] {
			plan.drop = append(plan.drop, it)
		}
	}
	var mgr *autocert.Manager
	if s.LetsEncrypt {
		if cur.mgr != nil && cur.settings.Domain == s.Domain && cur.settings.ACMEEmail == s.ACMEEmail {
			mgr = cur.mgr
		} else {
			if err := os.MkdirAll(plan.cacheDir, 0o700); err != nil {
				return nil, err
			}
			mgr = newACME(s, plan.cacheDir)
		}
	}
	h := cur.handler
	if h == nil {
		h = a.Handler()
	}
	plan.group = &listenerGroup{settings: s, mgr: mgr, handler: h}
	for _, sp := range fresh {
		ln, err := net.Listen("tcp", sp.addr)
		if err != nil {
			if portHeld(plan.drop, sp.addr) {
				plan.deferred = append(plan.deferred, sp)
				continue
			}
			plan.abort()
			if portHeld(plan.keep, sp.addr) {
				return nil, fmt.Errorf("端口 %s 仍被当前服务占用，请改用其他端口", portOf(sp.addr))
			}
			return nil, fmt.Errorf("无法监听 %s：%v", sp.addr, err)
		}
		plan.opened = append(plan.opened, bound{spec: sp, ln: ln})
	}
	return plan, nil
}

func (p *swapPlan) abort() {
	if p == nil {
		return
	}
	for i := range p.opened {
		_ = p.opened[i].ln.Close()
	}
	p.opened = nil
}

// commit 切换到新监听。需要先关掉当前端口才能绑定的部分会在返回后进行。
func (p *swapPlan) commit() bool {
	if p == nil {
		return false
	}
	g := p.group
	g.items = append(append([]bound{}, p.keep...), p.opened...)
	base := len(p.keep)
	for i := range p.opened {
		g.serveItem(base + i)
	}
	p.app.netMu.Lock()
	p.app.net = g
	p.app.netMu.Unlock()
	if len(p.drop) == 0 && len(p.deferred) == 0 {
		return false
	}
	go p.finish()
	return true
}

func (p *swapPlan) finish() {
	time.Sleep(400 * time.Millisecond)
	for i := range p.drop {
		shutdownBound(&p.drop[i])
	}
	var added []bound
	failed := false
	for _, sp := range p.deferred {
		ln, err := net.Listen("tcp", sp.addr)
		if err != nil {
			log.Printf("切换监听 %s 失败：%v", sp.addr, err)
			failed = true
			continue
		}
		added = append(added, bound{spec: sp, ln: ln})
	}
	if failed && len(added) == 0 {
		p.restore()
		return
	}
	p.app.netMu.Lock()
	if p.app.net == p.group {
		base := len(p.group.items)
		p.group.items = append(p.group.items, added...)
		for i := range added {
			p.group.serveItem(base + i)
		}
	} else {
		for i := range added {
			_ = added[i].ln.Close()
		}
	}
	p.app.netMu.Unlock()
}

func (p *swapPlan) restore() {
	g, err := openListeners(p.old, p.app.Handler(), p.cacheDir)
	if err != nil {
		log.Printf("原监听恢复失败：%v", err)
		return
	}
	g.serve()
	p.app.netMu.Lock()
	p.app.net = g
	p.app.settings = p.old
	p.app.Cfg.Listen = p.oldLn
	p.app.Cfg.PublicURL = p.oldURL
	p.app.netMu.Unlock()
	if err := writeServerSettings(serverSettingsPath(p.app.Cfg.DataDir), p.old); err != nil {
		log.Printf("恢复 server.json 失败：%v", err)
	}
	log.Printf("监听切换失败，已恢复 %s", p.old.listenSummary())
}

func portOf(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return strings.TrimPrefix(addr, ":")
	}
	return p
}

func portHeld(items []bound, addr string) bool {
	want := portOf(addr)
	for _, it := range items {
		if portOf(it.spec.addr) == want {
			return true
		}
	}
	return false
}
