package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fasteda/drive/internal/config"
)

// ServerSettings 是管理员保存的监听地址。文件存在时覆盖环境变量里的端口和对外地址。
type ServerSettings struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Domain      string `json:"domain"`
	LetsEncrypt bool   `json:"lets_encrypt"`
	ACMEEmail   string `json:"acme_email"`
}

func serverSettingsPath(dataDir string) string {
	return filepath.Join(dataDir, "server.json")
}

func (a *App) acmeCacheDir() string {
	return filepath.Join(a.Cfg.DataDir, "acme-cache")
}

func (a *App) loadNetworkSettings() {
	a.settings = settingsFromConfig(a.Cfg)
	path := serverSettingsPath(a.Cfg.DataDir)
	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("server.json: %v", err)
		}
		return
	}
	var s ServerSettings
	if err := json.Unmarshal(b, &s); err != nil {
		log.Printf("server.json ignored: %v", err)
		return
	}
	s = s.normalized()
	if err := s.validate(); err != nil {
		log.Printf("server.json ignored: %v", err)
		return
	}
	a.settings = s
	a.applySettings(s)
}

func settingsFromConfig(c config.Config) ServerSettings {
	host, port := "127.0.0.1", 8080
	if h, p, err := net.SplitHostPort(c.Listen); err == nil {
		if h != "" {
			host = h
		}
		if n, err := strconv.Atoi(p); err == nil {
			port = n
		}
	}
	return ServerSettings{Host: host, Port: port, ACMEEmail: c.AdminEmail}
}

func (a *App) applySettings(s ServerSettings) {
	prev := a.Cfg.PublicURL
	if s.LetsEncrypt {
		a.Cfg.Listen = ":" + strconv.Itoa(s.Port)
	} else {
		a.Cfg.Listen = s.bindAddr()
	}
	a.Cfg.PublicURL = s.publicURL(prev)
}

func writeServerSettings(path string, s ServerSettings) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s ServerSettings) normalized() ServerSettings {
	s.Host = strings.TrimSpace(s.Host)
	if s.Host != "" && net.ParseIP(s.Host) == nil {
		s.Host = strings.ToLower(s.Host)
	}
	s.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s.Domain)), ".")
	s.ACMEEmail = strings.TrimSpace(s.ACMEEmail)
	if s.Domain != "" || s.LetsEncrypt {
		s.Host = "0.0.0.0"
	} else if s.Host == "" {
		s.Host = "127.0.0.1"
	}
	return s
}

func (s ServerSettings) validate() error {
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("端口须在 1 到 65535 之间")
	}
	if s.Host != "" && net.ParseIP(s.Host) == nil && !validDomain(s.Host) {
		return fmt.Errorf("监听地址不正确")
	}
	if s.Domain != "" {
		if strings.ContainsAny(s.Domain, `/:@ \`) || net.ParseIP(s.Domain) != nil || !validDomain(s.Domain) {
			return fmt.Errorf("域名格式不正确，请只填写主机名，例如 files.example.com")
		}
	}
	if s.LetsEncrypt {
		if s.Domain == "" {
			return fmt.Errorf("开启自动证书必须填写域名")
		}
		if !strings.Contains(s.Domain, ".") || s.Domain == "localhost" || strings.HasSuffix(s.Domain, ".local") {
			return fmt.Errorf("Let's Encrypt 不能为 localhost、.local 或没有点的名称签发证书")
		}
		if s.Port == 80 {
			return fmt.Errorf("自动证书的 HTTPS 端口不能是 80，80 端口用于证书校验")
		}
	}
	if s.ACMEEmail != "" && !strings.Contains(s.ACMEEmail, "@") {
		return fmt.Errorf("证书联系邮箱格式不正确")
	}
	return nil
}

func validDomain(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) < 1 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

func (s ServerSettings) bindAddr() string {
	host := s.Host
	if host == "" {
		host = "127.0.0.1"
	}
	if s.Domain != "" || s.LetsEncrypt {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, strconv.Itoa(s.Port))
}

// publicURL 计算浏览器访问地址。无域名且监听所有网卡时，沿用原来的公网主机名。
func (s ServerSettings) publicURL(prev string) string {
	scheme := "http"
	if s.LetsEncrypt {
		scheme = "https"
	}
	host := s.Domain
	if host == "" {
		host = s.Host
		if host == "" || host == "0.0.0.0" || host == "::" {
			if u, err := url.Parse(prev); err == nil && u.Hostname() != "" && u.Hostname() != "0.0.0.0" {
				host = u.Hostname()
			} else {
				host = "127.0.0.1"
			}
		}
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if (scheme == "http" && s.Port == 80) || (scheme == "https" && s.Port == 443) {
		return scheme + "://" + host
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, s.Port)
}

func (s ServerSettings) listenSummary() string {
	parts := make([]string, 0, 2)
	for _, sp := range listenerSpecs(s) {
		parts = append(parts, sp.mode+" "+sp.addr)
	}
	return strings.Join(parts, ", ")
}
