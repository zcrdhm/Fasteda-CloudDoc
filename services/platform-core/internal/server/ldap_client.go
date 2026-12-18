package server

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// ldapTarget is one AD / FreeIPA connector as the directory server sees it.
type ldapTarget struct {
	Type       string
	Host       string
	Port       int
	UseTLS     bool
	BindDN     string
	Password   string
	BaseDN     string
	UserFilter string
}

func isMockDirectoryHost(host string) bool {
	return host == "mock-ad.local" || host == "mock-ipa.local"
}

// probeDirectory logs in with the service account and, when a base DN is set,
// checks that this account can read it. Nothing is saved by the caller until this returns nil.
func probeDirectory(t ldapTarget) (string, error) {
	if isMockDirectoryHost(t.Host) {
		return "这是内置演示目录，不连接外部服务器", nil
	}
	if strings.TrimSpace(t.BindDN) == "" || t.Password == "" {
		return "", fmt.Errorf("请填写服务账号和密码，保存前会用它登录目录")
	}
	conn, err := dialLDAP(t)
	if err != nil {
		return "", err
	}
	defer conn.c.Close()
	if err := conn.bind(t.BindDN, t.Password); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("已用服务账号登录 %s:%d", t.Host, t.Port)
	if strings.TrimSpace(t.BaseDN) != "" {
		if err := conn.readBase(t.BaseDN); err != nil {
			return "", err
		}
		msg += "，并确认 Base DN 可以读取"
	}
	return msg, nil
}

func listDirectoryUsers(t ldapTarget) ([]DirectoryUser, error) {
	if isMockDirectoryHost(t.Host) {
		if t.Type == "freeipa" {
			return []DirectoryUser{
				{Username: "ipa.user", DisplayName: "李明 (FreeIPA)", Email: "ipa.user@corp.local", Department: "研发部"},
				{Username: "ipa.ops", DisplayName: "王强 (FreeIPA)", Email: "ipa.ops@corp.local", Department: "运维部"},
			}, nil
		}
		return []DirectoryUser{
			{Username: "ad.user", DisplayName: "张伟 (AD)", Email: "ad.user@corp.local", Department: "研发部"},
			{Username: "ad.pm", DisplayName: "陈敏 (AD)", Email: "ad.pm@corp.local", Department: "产品部"},
			{Username: "ad.hr", DisplayName: "刘芳 (AD)", Email: "ad.hr@corp.local", Department: "人力资源部"},
		}, nil
	}
	if strings.TrimSpace(t.BaseDN) == "" {
		return nil, fmt.Errorf("请先填写 Base DN，才能从目录同步用户")
	}
	conn, err := dialLDAP(t)
	if err != nil {
		return nil, err
	}
	defer conn.c.Close()
	if err := conn.bind(t.BindDN, t.Password); err != nil {
		return nil, err
	}
	filter := directoryListFilter(t.Type, t.UserFilter)
	entries, err := conn.searchAll(t.BaseDN, 2, 30, filter, []string{
		"sAMAccountName", "uid", "displayName", "cn", "mail", "department", "objectClass", "objectCategory",
	})
	if err != nil {
		return nil, err
	}
	var users []DirectoryUser
	seen := map[string]bool{}
	for _, e := range entries {
		if isDirectoryNonUser(e.attrs) {
			continue
		}
		name := firstAttr(e.attrs, "sAMAccountName", "uid")
		if name == "" || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		users = append(users, DirectoryUser{
			Username:    name,
			DisplayName: firstAttr(e.attrs, "displayName", "cn"),
			Email:       firstAttr(e.attrs, "mail"),
			Department:  firstAttr(e.attrs, "department"),
		})
		if len(users) >= directorySyncMaxUsers {
			break
		}
	}
	return users, nil
}

// authenticateDirectoryUser checks an end-user password against AD / FreeIPA.
func authenticateDirectoryUser(t ldapTarget, username, password string) (string, error) {
	if isMockDirectoryHost(t.Host) {
		return "", errNotMock
	}
	if strings.TrimSpace(username) == "" || password == "" {
		return "", fmt.Errorf("目录用户名或密码不正确")
	}
	conn, err := dialLDAP(t)
	if err != nil {
		return "", err
	}
	defer conn.c.Close()
	if err := conn.bind(t.BindDN, t.Password); err != nil {
		return "", err
	}
	filter := directoryLoginFilter(t.Type, t.UserFilter, username)
	base := t.BaseDN
	entries, code, diag, err := conn.search(base, 2, 2, 10, filter, []string{"dn", "1.1"})
	if err != nil {
		return "", err
	}
	if code != 0 && code != 4 {
		return "", ldapFailure("查找目录用户", code, diag)
	}
	if len(entries) == 0 {
		return "", fmt.Errorf("目录中没有这个用户")
	}
	userConn, err := dialLDAP(t)
	if err != nil {
		return "", err
	}
	defer userConn.c.Close()
	if err := userConn.bind(entries[0].dn, password); err != nil {
		return "", fmt.Errorf("目录用户名或密码不正确")
	}
	prefix := "ad"
	if t.Type == "freeipa" {
		prefix = "ipa"
	}
	return prefix + ":" + strings.TrimSpace(username), nil
}

var errNotMock = fmt.Errorf("not mock directory")

type ldapSession struct {
	c    net.Conn
	next int
}

type ldapEntry struct {
	dn    string
	attrs map[string][]string
}

func dialLDAP(t ldapTarget) (*ldapSession, error) {
	port := t.Port
	if port == 0 {
		if t.UseTLS {
			port = 636
		} else {
			port = 389
		}
	}
	addr := net.JoinHostPort(t.Host, strconv.Itoa(port))
	d := &net.Dialer{Timeout: 8 * time.Second}
	var (
		c   net.Conn
		err error
	)
	if t.UseTLS {
		c, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: t.Host, MinVersion: tls.VersionTLS12})
	} else {
		c, err = d.Dial("tcp", addr)
	}
	if err != nil {
		return nil, friendlyDialErr(t.Host, port, err)
	}
	_ = c.SetDeadline(time.Now().Add(35 * time.Second))
	return &ldapSession{c: c, next: 1}, nil
}

func friendlyDialErr(host string, port int, err error) error {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return fmt.Errorf("无法解析主机 %s", host)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return fmt.Errorf("连接 %s:%d 超时，请检查地址、端口和防火墙", host, port)
	}
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	if errors.As(err, &ua) || errors.As(err, &hn) {
		return fmt.Errorf("目录服务器证书不受信任或与主机名不符。请填写证书上的域名，或取消「使用 TLS」后用 389 端口（仅限内网）")
	}
	return fmt.Errorf("无法连接 %s:%d：%v", host, port, err)
}

func (s *ldapSession) bind(dn, password string) error {
	body := append(berInt(3), berOctet(dn)...)
	body = append(body, berTLV(0x80, []byte(password))...)
	op := berTLV(0x60, body)
	tag, content, err := s.exchange(op)
	if err != nil {
		return fmt.Errorf("登录目录失败：%v", err)
	}
	if tag != 0x61 {
		return fmt.Errorf("目录服务器返回了无法识别的登录结果")
	}
	code, _, diag := ldapResult(content)
	if code != 0 {
		return ldapFailure("登录目录", code, diag)
	}
	return nil
}

func (s *ldapSession) readBase(baseDN string) error {
	_, code, diag, err := s.search(baseDN, 0, 1, 8, "(objectClass=*)", []string{"1.1"})
	if err != nil {
		return err
	}
	if code != 0 && code != 4 {
		if code == 32 {
			return fmt.Errorf("Base DN 不存在，或服务账号无权读取")
		}
		return ldapFailure("读取 Base DN", code, diag)
	}
	return nil
}

const (
	ldapPagedResultsOID   = "1.2.840.113556.1.4.319"
	directorySyncPageSize = 500
	directorySyncMaxUsers = 50000
)

func (s *ldapSession) search(base string, scope, sizeLimit, timeLimit int, filter string, attrs []string) ([]ldapEntry, int, string, error) {
	entries, code, diag, _, err := s.searchPage(base, scope, sizeLimit, timeLimit, filter, attrs, nil, 0)
	return entries, code, diag, err
}

// searchAll walks the directory with Simple Paged Results so AD's ~1000 page
// size does not truncate a full sync.
func (s *ldapSession) searchAll(base string, scope, timeLimit int, filter string, attrs []string) ([]ldapEntry, error) {
	var (
		all    []ldapEntry
		cookie []byte
	)
	for page := 0; page < directorySyncMaxUsers/directorySyncPageSize+1; page++ {
		entries, code, diag, next, err := s.searchPage(base, scope, 0, timeLimit, filter, attrs, cookie, directorySyncPageSize)
		if err != nil {
			return nil, err
		}
		if code != 0 && code != 4 {
			return nil, ldapFailure("同步目录", code, diag)
		}
		all = append(all, entries...)
		if len(next) == 0 || len(all) >= directorySyncMaxUsers {
			return all, nil
		}
		cookie = next
	}
	return all, nil
}

func (s *ldapSession) searchPage(base string, scope, sizeLimit, timeLimit int, filter string, attrs []string, cookie []byte, pageSize int) ([]ldapEntry, int, string, []byte, error) {
	raw, err := encodeFilter(filter)
	if err != nil {
		return nil, 0, "", nil, err
	}
	body := append(berOctet(base), berEnum(scope)...)
	body = append(body, berEnum(0)...)
	body = append(body, berInt(sizeLimit)...)
	body = append(body, berInt(timeLimit)...)
	body = append(body, berTLV(0x01, []byte{0})...)
	body = append(body, raw...)
	var attrBytes []byte
	for _, a := range attrs {
		if a == "dn" {
			continue
		}
		attrBytes = append(attrBytes, berOctet(a)...)
	}
	body = append(body, berTLV(0x30, attrBytes)...)
	op := berTLV(0x63, body)
	var controls []byte
	if pageSize > 0 {
		controls = berTLV(0xa0, ldapPagedControl(pageSize, cookie))
	}
	if len(controls) > 0 {
		err = s.writeMsg(op, controls)
	} else {
		err = s.writeMsg(op)
	}
	if err != nil {
		return nil, 0, "", nil, err
	}
	var entries []ldapEntry
	for {
		tag, content, ctrl, err := s.readOp()
		if err != nil {
			return nil, 0, "", nil, fmt.Errorf("读取目录结果失败：%v", err)
		}
		switch tag {
		case 0x64: // search result entry
			if sizeLimit == 0 || len(entries) < sizeLimit {
				entries = append(entries, parseEntry(content))
			}
		case 0x65: // search result done
			code, _, diag := ldapResult(content)
			return entries, code, diag, parsePagedCookie(ctrl), nil
		case 0x73: // search result reference
			continue
		default:
			return nil, 0, "", nil, fmt.Errorf("目录服务器返回了无法识别的查询结果")
		}
	}
}

func ldapPagedControl(size int, cookie []byte) []byte {
	val := berTLV(0x30, append(berInt(size), berTLV(0x04, cookie)...))
	// criticality FALSE so servers that ignore paging still answer the first page
	ctrl := append(berOctet(ldapPagedResultsOID), berTLV(0x01, []byte{0})...)
	ctrl = append(ctrl, berTLV(0x04, val)...)
	return berTLV(0x30, ctrl)
}

func parsePagedCookie(controls []byte) []byte {
	items, err := parseSeq(controls)
	if err != nil {
		return nil
	}
	for _, it := range items {
		if it.tag != 0x30 {
			continue
		}
		parts, err := parseSeq(it.content)
		if err != nil || len(parts) == 0 || string(parts[0].content) != ldapPagedResultsOID {
			continue
		}
		var value []byte
		for _, p := range parts[1:] {
			if p.tag == 0x04 {
				value = p.content
			}
		}
		if len(value) == 0 {
			return nil
		}
		seq, err := parseSeq(value)
		if err != nil {
			return nil
		}
		for _, p := range seq {
			if p.tag == 0x04 {
				return p.content
			}
		}
	}
	return nil
}

func (s *ldapSession) exchange(op []byte) (byte, []byte, error) {
	if err := s.writeMsg(op); err != nil {
		return 0, nil, err
	}
	tag, content, _, err := s.readOp()
	return tag, content, err
}

func (s *ldapSession) writeMsg(op []byte, extra ...[]byte) error {
	id := s.next
	s.next++
	body := append(berInt(id), op...)
	for _, x := range extra {
		body = append(body, x...)
	}
	msg := berTLV(0x30, body)
	_, err := s.c.Write(msg)
	return err
}

func (s *ldapSession) readOp() (byte, []byte, []byte, error) {
	tag, content, err := readBER(s.c)
	if err != nil {
		return 0, nil, nil, err
	}
	if tag != 0x30 {
		return 0, nil, nil, fmt.Errorf("bad ldap message")
	}
	items, err := parseSeq(content)
	if err != nil || len(items) < 2 {
		return 0, nil, nil, fmt.Errorf("short ldap message")
	}
	var controls []byte
	for _, it := range items[2:] {
		if it.tag == 0xa0 {
			controls = it.content
			break
		}
	}
	return items[1].tag, items[1].content, controls, nil
}

func ldapFailure(action string, code int, diag string) error {
	diag = strings.TrimSpace(diag)
	if len(diag) > 180 {
		diag = diag[:180]
	}
	switch code {
	case 49:
		if action == "登录目录" {
			return fmt.Errorf("服务账号或密码不正确")
		}
		return fmt.Errorf("目录用户名或密码不正确")
	case 32:
		return fmt.Errorf("Base DN 不存在，或服务账号无权读取")
	case 50:
		return fmt.Errorf("服务账号没有读取该目录的权限")
	case 34:
		return fmt.Errorf("Bind DN 格式不被目录服务器接受")
	default:
		if diag != "" {
			return fmt.Errorf("%s失败（%d）：%s", action, code, diag)
		}
		return fmt.Errorf("%s失败（错误码 %d）", action, code)
	}
}

func ldapResult(content []byte) (code int, matched, diag string) {
	items, err := parseSeq(content)
	if err != nil || len(items) == 0 {
		return -1, "", ""
	}
	code = berIntValue(items[0].content)
	if len(items) > 1 {
		matched = string(items[1].content)
	}
	if len(items) > 2 {
		diag = string(items[2].content)
	}
	return code, matched, diag
}

func parseEntry(content []byte) ldapEntry {
	items, err := parseSeq(content)
	e := ldapEntry{attrs: map[string][]string{}}
	if err != nil || len(items) == 0 {
		return e
	}
	e.dn = string(items[0].content)
	if len(items) < 2 {
		return e
	}
	attrs, err := parseSeq(items[1].content)
	if err != nil {
		return e
	}
	for _, a := range attrs {
		pair, err := parseSeq(a.content)
		if err != nil || len(pair) < 2 {
			continue
		}
		name := string(pair[0].content)
		vals, err := parseSeq(pair[1].content)
		if err != nil {
			continue
		}
		for _, v := range vals {
			e.attrs[name] = append(e.attrs[name], string(v.content))
		}
	}
	return e
}

func firstAttr(attrs map[string][]string, names ...string) string {
	for _, want := range names {
		for k, vs := range attrs {
			if strings.EqualFold(k, want) {
				for _, v := range vs {
					if strings.TrimSpace(v) != "" {
						return v
					}
				}
			}
		}
	}
	return ""
}

func directoryPersonFilter(typ string) string {
	if typ == "freeipa" {
		return "(&(objectClass=person)(objectClass=posixAccount))"
	}
	// AD: person+user keeps real accounts; groups and computers also have sAMAccountName.
	return "(&(objectCategory=person)(objectClass=user))"
}

func andLDAPFilters(parts ...string) string {
	var clauses []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, "(") {
			p = "(" + p + ")"
		}
		clauses = append(clauses, p)
	}
	switch len(clauses) {
	case 0:
		return "(objectClass=*)"
	case 1:
		return clauses[0]
	default:
		return "(&" + strings.Join(clauses, "") + ")"
	}
}

func directoryListFilter(typ, userFilter string) string {
	f := strings.TrimSpace(userFilter)
	if strings.Contains(f, "{username}") {
		f = strings.ReplaceAll(f, "{username}", "*")
	}
	if f == "" {
		if typ == "freeipa" {
			f = "(uid=*)"
		} else {
			f = "(sAMAccountName=*)"
		}
	}
	return andLDAPFilters(directoryPersonFilter(typ), f)
}

func directoryLoginFilter(typ, userFilter, username string) string {
	f := strings.TrimSpace(userFilter)
	if strings.Contains(f, "{username}") {
		f = strings.ReplaceAll(f, "{username}", ldapFilterEscape(username))
	}
	if f == "" || !strings.Contains(userFilter, "{username}") {
		attr := "sAMAccountName"
		if typ == "freeipa" {
			attr = "uid"
		}
		f = "(" + attr + "=" + ldapFilterEscape(username) + ")"
	}
	return andLDAPFilters(directoryPersonFilter(typ), f)
}

func isDirectoryNonUser(attrs map[string][]string) bool {
	var hasPerson, hasGroup, hasComputer bool
	for k, vs := range attrs {
		switch {
		case strings.EqualFold(k, "objectCategory"):
			for _, v := range vs {
				low := strings.ToLower(v)
				if strings.Contains(low, "group") {
					hasGroup = true
				}
				if strings.Contains(low, "computer") {
					hasComputer = true
				}
				if strings.Contains(low, "person") {
					hasPerson = true
				}
			}
		case strings.EqualFold(k, "objectClass"):
			for _, v := range vs {
				switch strings.ToLower(v) {
				case "person", "organizationalperson", "inetorgperson":
					hasPerson = true
				case "group", "groupofnames", "groupofuniquenames", "posixgroup":
					hasGroup = true
				case "computer":
					hasComputer = true
				}
			}
		}
	}
	if hasComputer {
		return true
	}
	if hasGroup && !hasPerson {
		return true
	}
	return false
}

func ldapFilterEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\', '*', '(', ')', 0:
			fmt.Fprintf(&b, "\\%02x", c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

type berItem struct {
	tag     byte
	content []byte
}

func parseSeq(content []byte) ([]berItem, error) {
	var out []berItem
	for len(content) > 0 {
		tag, body, rest, err := splitBER(content)
		if err != nil {
			return nil, err
		}
		out = append(out, berItem{tag: tag, content: body})
		content = rest
	}
	return out, nil
}

func readBER(r io.Reader) (byte, []byte, error) {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, nil, err
	}
	tag := b[0]
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, nil, err
	}
	n, err := berLen(r, b[0])
	if err != nil {
		return 0, nil, err
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return tag, body, nil
}

func splitBER(in []byte) (tag byte, content, rest []byte, err error) {
	if len(in) < 2 {
		return 0, nil, nil, fmt.Errorf("truncated ber")
	}
	tag = in[0]
	n, used, err := berLenBytes(in[1:])
	if err != nil {
		return 0, nil, nil, err
	}
	start := 1 + used
	if len(in) < start+n {
		return 0, nil, nil, fmt.Errorf("truncated ber")
	}
	return tag, in[start : start+n], in[start+n:], nil
}

func berLen(r io.Reader, first byte) (int, error) {
	if first < 128 {
		return int(first), nil
	}
	nb := int(first & 0x7f)
	if nb == 0 || nb > 4 {
		return 0, fmt.Errorf("bad ber length")
	}
	buf := make([]byte, nb)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, err
	}
	n := 0
	for _, b := range buf {
		n = n<<8 | int(b)
	}
	return n, nil
}

func berLenBytes(in []byte) (n, used int, err error) {
	if len(in) == 0 {
		return 0, 0, fmt.Errorf("bad ber length")
	}
	if in[0] < 128 {
		return int(in[0]), 1, nil
	}
	nb := int(in[0] & 0x7f)
	if nb == 0 || nb > 4 || len(in) < 1+nb {
		return 0, 0, fmt.Errorf("bad ber length")
	}
	for _, b := range in[1 : 1+nb] {
		n = n<<8 | int(b)
	}
	return n, 1 + nb, nil
}

func berTLV(tag byte, content []byte) []byte {
	out := []byte{tag}
	out = append(out, berLength(len(content))...)
	return append(out, content...)
}

func berLength(n int) []byte {
	if n < 128 {
		return []byte{byte(n)}
	}
	var tmp [4]byte
	i := 4
	for n > 0 {
		i--
		tmp[i] = byte(n)
		n >>= 8
	}
	out := []byte{0x80 | byte(4-i)}
	return append(out, tmp[i:]...)
}

func berInt(v int) []byte {
	return berTLV(0x02, berIntBytes(v))
}

func berEnum(v int) []byte {
	return berTLV(0x0a, berIntBytes(v))
}

func berIntBytes(v int) []byte {
	if v == 0 {
		return []byte{0}
	}
	var tmp [8]byte
	n := uint64(int64(v))
	i := 8
	for {
		i--
		tmp[i] = byte(n)
		n >>= 8
		if n == 0 || n == ^uint64(0) {
			if v > 0 && tmp[i]&0x80 != 0 {
				i--
				tmp[i] = 0
			} else if v < 0 && tmp[i]&0x80 == 0 {
				i--
				tmp[i] = 0xff
			}
			break
		}
	}
	return tmp[i:]
}

func berIntValue(b []byte) int {
	n := 0
	for _, c := range b {
		n = n<<8 | int(c)
	}
	if len(b) > 0 && b[0]&0x80 != 0 {
		shift := 32 - len(b)*8
		if shift > 0 {
			n = int(int32(n<<shift) >> shift)
		}
	}
	return n
}

func berOctet(s string) []byte {
	return berTLV(0x04, []byte(s))
}

func encodeFilter(f string) ([]byte, error) {
	f = strings.TrimSpace(f)
	if len(f) < 2 || f[0] != '(' || f[len(f)-1] != ')' {
		return nil, fmt.Errorf("用户过滤器格式不正确")
	}
	inner := f[1 : len(f)-1]
	if inner == "" {
		return nil, fmt.Errorf("用户过滤器格式不正确")
	}
	switch inner[0] {
	case '&', '|', '!':
		tag := byte(0xa0)
		if inner[0] == '|' {
			tag = 0xa1
		} else if inner[0] == '!' {
			tag = 0xa2
		}
		rest := inner[1:]
		var parts []byte
		for len(rest) > 0 {
			if rest[0] != '(' {
				return nil, fmt.Errorf("用户过滤器格式不正确")
			}
			end := matchParen(rest)
			if end < 0 {
				return nil, fmt.Errorf("用户过滤器格式不正确")
			}
			sub, err := encodeFilter(rest[:end])
			if err != nil {
				return nil, err
			}
			parts = append(parts, sub...)
			rest = rest[end:]
		}
		return berTLV(tag, parts), nil
	}
	attr, op, value, ok := splitFilterTerm(inner)
	if !ok || attr == "" {
		return nil, fmt.Errorf("用户过滤器格式不正确")
	}
	switch op {
	case "=":
		if value == "*" {
			return berTLV(0x87, []byte(attr)), nil
		}
		if strings.Contains(value, "*") {
			return encodeSubstring(attr, value)
		}
		return berTLV(0xa3, append(berOctet(attr), berOctet(unescapeFilter(value))...)), nil
	case ">=":
		return berTLV(0xa5, append(berOctet(attr), berOctet(unescapeFilter(value))...)), nil
	case "<=":
		return berTLV(0xa6, append(berOctet(attr), berOctet(unescapeFilter(value))...)), nil
	default:
		return nil, fmt.Errorf("用户过滤器格式不正确")
	}
}

func encodeSubstring(attr, value string) ([]byte, error) {
	parts := strings.Split(value, "*")
	var seq []byte
	for i, p := range parts {
		if p == "" {
			continue
		}
		tag := byte(0x81) // any
		if i == 0 {
			tag = 0x80 // initial
		} else if i == len(parts)-1 {
			tag = 0x82 // final
		}
		seq = append(seq, berTLV(tag, []byte(unescapeFilter(p)))...)
	}
	body := append(berOctet(attr), berTLV(0x30, seq)...)
	return berTLV(0xa4, body), nil
}

func splitFilterTerm(inner string) (attr, op, value string, ok bool) {
	for _, candidate := range []string{">=", "<=", "="} {
		if i := strings.Index(inner, candidate); i > 0 {
			return inner[:i], candidate, inner[i+len(candidate):], true
		}
	}
	return "", "", "", false
}

func matchParen(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func unescapeFilter(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+2 < len(s) {
			h, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err == nil {
				b.WriteByte(byte(h))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
