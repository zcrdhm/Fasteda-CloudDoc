package syncclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// TokenStore keeps the device API token out of the plain-text config file by delegating to the
// operating system's credential facility.
type TokenStore interface {
	Name() string
	Save(account, token string) error
	Load(account string) (string, error)
	Delete(account string) error
}

const keyringService = "fasteda-drive"

var tokenStore TokenStore

// SetTokenStore overrides the credential backend (tests inject a fake; nil restores auto-detect).
func SetTokenStore(s TokenStore) { tokenStore = s }

func currentTokenStore() TokenStore {
	if tokenStore != nil {
		return tokenStore
	}
	tokenStore = detectTokenStore()
	return tokenStore
}

// NoTokenStore means "no OS keyring available": tokens fall back to the 0600 config file.
type noTokenStore struct{}

func (noTokenStore) Name() string                { return "" }
func (noTokenStore) Save(string, string) error   { return errors.New("no credential store") }
func (noTokenStore) Load(string) (string, error) { return "", errors.New("no credential store") }
func (noTokenStore) Delete(string) error         { return nil }

func detectTokenStore() TokenStore {
	switch runtime.GOOS {
	case "linux":
		if p, err := exec.LookPath("secret-tool"); err == nil {
			return &secretToolStore{bin: p}
		}
	case "darwin":
		if p, err := exec.LookPath("security"); err == nil {
			return &macKeychainStore{bin: p}
		}
	case "windows":
		if p, err := exec.LookPath("powershell"); err == nil {
			return &dpapiStore{bin: p}
		}
	}
	return noTokenStore{}
}

func runCmd(timeout time.Duration, stdin string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %v %s", filepath.Base(name), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimRight(out.String(), "\r\n"), nil
}

// --- Linux: libsecret via secret-tool (GNOME Keyring / KWallet secret service) ------------------

type secretToolStore struct{ bin string }

func (s *secretToolStore) Name() string { return "keyring" }
func (s *secretToolStore) Save(account, token string) error {
	_, err := runCmd(8*time.Second, token, s.bin, "store", "--label=Fasteda Drive", "service", keyringService, "account", account)
	return err
}
func (s *secretToolStore) Load(account string) (string, error) {
	out, err := runCmd(8*time.Second, "", s.bin, "lookup", "service", keyringService, "account", account)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "", errors.New("not found")
	}
	return out, nil
}
func (s *secretToolStore) Delete(account string) error {
	_, err := runCmd(8*time.Second, "", s.bin, "clear", "service", keyringService, "account", account)
	return err
}

// --- macOS: login Keychain ----------------------------------------------------------------------

type macKeychainStore struct{ bin string }

func (s *macKeychainStore) Name() string { return "keyring" }
func (s *macKeychainStore) Save(account, token string) error {
	_, err := runCmd(8*time.Second, "", s.bin, "add-generic-password", "-U", "-s", keyringService, "-a", account, "-w", token)
	return err
}
func (s *macKeychainStore) Load(account string) (string, error) {
	return runCmd(8*time.Second, "", s.bin, "find-generic-password", "-s", keyringService, "-a", account, "-w")
}
func (s *macKeychainStore) Delete(account string) error {
	_, err := runCmd(8*time.Second, "", s.bin, "delete-generic-password", "-s", keyringService, "-a", account)
	return err
}

// --- Windows: DPAPI-protected blob (bound to the user account) ----------------------------------

type dpapiStore struct{ bin string }

func (s *dpapiStore) Name() string { return "keyring" }
func (s *dpapiStore) file(account string) string {
	sum := sha256.Sum256([]byte(account))
	return filepath.Join(DefaultConfigDir(), "token-"+hex.EncodeToString(sum[:6])+".dpapi")
}
func (s *dpapiStore) Save(account, token string) error {
	blob, err := runCmd(15*time.Second, token, s.bin, "-NoProfile", "-NonInteractive", "-Command",
		`$t=[Console]::In.ReadToEnd().Trim(); ConvertTo-SecureString $t -AsPlainText -Force | ConvertFrom-SecureString`)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(DefaultConfigDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.file(account), []byte(blob), 0o600)
}
func (s *dpapiStore) Load(account string) (string, error) {
	b, err := os.ReadFile(s.file(account))
	if err != nil {
		return "", err
	}
	return runCmd(15*time.Second, strings.TrimSpace(string(b)), s.bin, "-NoProfile", "-NonInteractive", "-Command",
		`$b=[Console]::In.ReadToEnd().Trim(); $s=ConvertTo-SecureString $b; `+
			`[Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($s))`)
}
func (s *dpapiStore) Delete(account string) error { return os.Remove(s.file(account)) }
