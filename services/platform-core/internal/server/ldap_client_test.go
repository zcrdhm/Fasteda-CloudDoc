package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fasteda/drive/internal/config"
)

func TestDirectoryAccountEmailFromBaseDN(t *testing.T) {
	if got := domainFromBaseDN("DC=do2,DC=cn"); got != "do2.cn" {
		t.Fatalf("base dn domain %q", got)
	}
	if got := directoryAccountEmail("chenhuijun", "DC=do2,DC=cn", "192.168.122.12"); got != "chenhuijun@do2.cn" {
		t.Fatalf("email %q", got)
	}
	if got := directoryAccountEmail("alice", "", "192.168.122.12"); got != "alice@corp.local" {
		t.Fatalf("ip host fallback %q", got)
	}
	if got := directoryAccountEmail("bob", "", "ad.example.com"); got != "bob@ad.example.com" {
		t.Fatalf("dns host %q", got)
	}
	if looksLikeIPHost("mock-ad.local") || !looksLikeIPHost("192.168.122.12") {
		t.Fatal("ip host detection")
	}
}

func TestDirectoryListFilterExcludesGroups(t *testing.T) {
	ad := directoryListFilter("windows_ad", "(sAMAccountName={username})")
	if !strings.Contains(ad, "objectCategory=person") || !strings.Contains(ad, "objectClass=user") || !strings.Contains(ad, "sAMAccountName=*") {
		t.Fatalf("ad filter %q", ad)
	}
	ipa := directoryListFilter("freeipa", "")
	if !strings.Contains(ipa, "posixAccount") || !strings.Contains(ipa, "uid=*") {
		t.Fatalf("ipa filter %q", ipa)
	}
	login := directoryLoginFilter("windows_ad", "(sAMAccountName={username})", "alice)")
	if !strings.Contains(login, `sAMAccountName=alice\29`) || strings.Contains(login, "{username}") {
		t.Fatalf("login filter %q", login)
	}
	if !isDirectoryNonUser(map[string][]string{"objectClass": {"top", "group"}, "sAMAccountName": {"12IC_19"}}) {
		t.Fatal("group should be skipped")
	}
	if isDirectoryNonUser(map[string][]string{"objectClass": {"top", "person", "user"}, "sAMAccountName": {"alice"}}) {
		t.Fatal("user should be kept")
	}
}

func TestLDAPBindPacket(t *testing.T) {
	body := append(berInt(3), berOctet("cn=a")...)
	body = append(body, berTLV(0x80, []byte("p"))...)
	msg := berTLV(0x30, append(berInt(1), berTLV(0x60, body)...))
	want := []byte{
		0x30, 0x11,
		0x02, 0x01, 0x01,
		0x60, 0x0c,
		0x02, 0x01, 0x03,
		0x04, 0x04, 'c', 'n', '=', 'a',
		0x80, 0x01, 'p',
	}
	if !bytes.Equal(msg, want) {
		t.Fatalf("bind packet %x", msg)
	}
}

func TestProbeAndListAgainstFakeLDAP(t *testing.T) {
	host, port := startFakeLDAP(t, "secret")
	target := ldapTarget{
		Type: "windows_ad", Host: host, Port: port, BindDN: "cn=svc,dc=example,dc=com",
		Password: "secret", BaseDN: "dc=example,dc=com", UserFilter: "(sAMAccountName={username})",
	}
	msg, err := probeDirectory(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "已用服务账号登录") || !strings.Contains(msg, "Base DN") {
		t.Fatalf("message %q", msg)
	}
	target.Password = "nope"
	if _, err := probeDirectory(target); err == nil || !strings.Contains(err.Error(), "服务账号或密码不正确") {
		t.Fatalf("bad password: %v", err)
	}
	target.Password = "secret"
	users, err := listDirectoryUsers(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Username != "alice" || users[0].Email != "alice@example.com" {
		t.Fatalf("users %+v", users)
	}
	subject, err := authenticateDirectoryUser(target, "alice", "userpw")
	if err != nil || subject != "ad:alice" {
		t.Fatalf("auth %q %v", subject, err)
	}
	if _, err := authenticateDirectoryUser(target, "alice", "wrong"); err == nil || !strings.Contains(err.Error(), "目录用户名或密码不正确") {
		t.Fatalf("bad user password: %v", err)
	}
	mockMsg, err := probeDirectory(ldapTarget{Type: "windows_ad", Host: "mock-ad.local"})
	if err != nil || !strings.Contains(mockMsg, "内置演示目录") {
		t.Fatalf("mock probe %q %v", mockMsg, err)
	}
}

func TestConnectorSaveProbesBeforeWrite(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.DatabaseURL = "sqlite://" + filepath.Join(dir, "t.db")
	cfg.Listen = "127.0.0.1:0"
	cfg.PublicURL = "http://test"
	cfg.JWTSecret = "unit-test-secret-0123456789abcdef"
	cfg.AdminEmail = "admin@test.local"
	cfg.AdminPassword = "AdminPass123!"
	cfg.Office.Provider = "builtin"
	cfg.Office.DSURL = "http://127.0.0.1:8088"
	cfg.Office.JWTSecret = "office-test-secret-0123456789"
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = app.Close()
	})
	tok := ldapLogin(t, ts.URL, cfg.AdminEmail, cfg.AdminPassword)
	host, port := startFakeLDAP(t, "secret")

	code, body := ldapJSON(t, "POST", ts.URL+"/api/v1/directory-connectors", tok, map[string]any{
		"type": "windows_ad", "host": "127.0.0.1", "port": 1, "use_tls": false,
		"bind_dn": "cn=svc,dc=example,dc=com", "bind_password": "secret", "base_dn": "dc=example,dc=com",
	})
	if code != 400 || !strings.Contains(strField(body, "error"), "无法连接") {
		t.Fatalf("dead port create %d %v", code, body)
	}
	if n := ldapConnectorCount(t, ts.URL, tok); n != 0 {
		t.Fatalf("failed probe still saved %d connectors", n)
	}

	code, body = ldapJSON(t, "POST", ts.URL+"/api/v1/directory-connectors", tok, map[string]any{
		"type": "windows_ad", "host": "mock-ad.local",
	})
	if code != 201 {
		t.Fatalf("mock create %d %v", code, body)
	}

	code, body = ldapJSON(t, "POST", ts.URL+"/api/v1/directory-connectors", tok, map[string]any{
		"type": "windows_ad", "host": host, "port": port, "use_tls": false,
		"bind_dn": "cn=svc,dc=example,dc=com", "bind_password": "secret", "base_dn": "dc=example,dc=com",
	})
	if code != 201 {
		t.Fatalf("fake create %d %v", code, body)
	}
	id, _ := body["id"].(string)
	if id == "" {
		t.Fatal("missing id")
	}

	code, body = ldapJSON(t, "POST", ts.URL+"/api/v1/directory-connectors/test", tok, map[string]any{
		"id": id, "type": "windows_ad", "host": host, "port": port, "use_tls": false,
		"bind_dn": "cn=svc,dc=example,dc=com", "bind_password": "", "base_dn": "dc=example,dc=com",
	})
	if code != 200 || !strings.Contains(strField(body, "message"), "已用服务账号登录") {
		t.Fatalf("test reuse password %d %v", code, body)
	}
	if n := ldapConnectorCount(t, ts.URL, tok); n != 2 {
		t.Fatalf("test endpoint wrote a connector, count %d", n)
	}

	code, body = ldapJSON(t, "PUT", ts.URL+"/api/v1/directory-connectors/"+id, tok, map[string]any{
		"type": "windows_ad", "host": "127.0.0.1", "port": 1, "use_tls": false,
		"bind_dn": "cn=svc,dc=example,dc=com", "bind_password": "", "base_dn": "dc=example,dc=com",
	})
	if code != 400 {
		t.Fatalf("dead update %d %v", code, body)
	}
	if got := ldapConnectorHost(t, ts.URL, tok, id); got != host {
		t.Fatalf("failed update changed host to %q", got)
	}

	code, syncBody := ldapJSON(t, "POST", ts.URL+"/api/v1/directory-connectors/"+id+"/sync", tok, map[string]any{})
	if code != 200 || intField(syncBody, "total") != 1 {
		t.Fatalf("sync %d %v", code, syncBody)
	}
}

func startFakeLDAP(t *testing.T, servicePassword string) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakeLDAP(c, servicePassword)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func serveFakeLDAP(c net.Conn, servicePassword string) {
	defer c.Close()
	for {
		tag, content, err := readBER(c)
		if err != nil || tag != 0x30 {
			return
		}
		items, err := parseSeq(content)
		if err != nil || len(items) < 2 {
			return
		}
		id := berIntValue(items[0].content)
		switch items[1].tag {
		case 0x60:
			parts, _ := parseSeq(items[1].content)
			pw := ""
			dn := ""
			if len(parts) >= 3 {
				dn = string(parts[1].content)
				pw = string(parts[2].content)
			}
			code := 49
			if pw == servicePassword || (strings.Contains(dn, "cn=alice") && pw == "userpw") {
				code = 0
			}
			writeFakeLDAPResult(c, id, 0x61, code)
		case 0x63:
			writeFakeLDAPEntry(c, id)
			writeFakeLDAPResult(c, id, 0x65, 0)
		default:
			return
		}
	}
}

func writeFakeLDAPResult(c net.Conn, id int, app byte, code int) {
	body := append(berEnum(code), berOctet("")...)
	body = append(body, berOctet("")...)
	_, _ = c.Write(berTLV(0x30, append(berInt(id), berTLV(app, body)...)))
}

func writeFakeLDAPEntry(c net.Conn, id int) {
	attr := func(name, val string) []byte {
		return berTLV(0x30, append(berOctet(name), berTLV(0x31, berOctet(val))...))
	}
	attrs := append(attr("sAMAccountName", "alice"), attr("displayName", "Alice")...)
	attrs = append(attrs, attr("mail", "alice@example.com")...)
	attrs = append(attrs, attr("department", "研发")...)
	body := append(berOctet("cn=alice,dc=example,dc=com"), berTLV(0x30, attrs)...)
	_, _ = c.Write(berTLV(0x30, append(berInt(id), berTLV(0x64, body)...)))
}

func ldapLogin(t *testing.T, base, email, password string) string {
	t.Helper()
	code, body := ldapJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": email, "password": password})
	if code != 200 {
		t.Fatalf("login %d %v", code, body)
	}
	tok, _ := body["token"].(string)
	if tok == "" {
		t.Fatal("no token")
	}
	return tok
}

func ldapJSON(t *testing.T, method, url, token string, payload any) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func ldapConnectorCount(t *testing.T, base, tok string) int {
	t.Helper()
	code, body := ldapJSON(t, "GET", base+"/api/v1/directory-connectors", tok, nil)
	if code != 200 {
		t.Fatalf("list %d %v", code, body)
	}
	items, _ := body["items"].([]any)
	return len(items)
}

func ldapConnectorHost(t *testing.T, base, tok, id string) string {
	t.Helper()
	_, body := ldapJSON(t, "GET", base+"/api/v1/directory-connectors", tok, nil)
	items, _ := body["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["id"] == id {
			s, _ := m["host"].(string)
			return s
		}
	}
	return ""
}

func strField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func intField(m map[string]any, key string) int {
	switch n := m[key].(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return -1
	}
}
