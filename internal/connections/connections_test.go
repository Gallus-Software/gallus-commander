package connections

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sample(name string) Connection {
	return Connection{Name: name, Protocol: SFTP, Host: "example.org", Port: 2222, User: "u",
		StartDir: "/srv", Auth: AuthKey, KeyFile: "/home/u/.ssh/id"}
}

func TestSaveAndReloadKeepsEverything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "connections.toml")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Save(sample("Work"))
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID == "" {
		t.Error("a new connection must get an id")
	}
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := again.Get(saved.ID)
	if err != nil || got != saved {
		t.Errorf("reloaded %+v, %v; want %+v", got, err, saved)
	}
}

func TestFileHasNoPasswordFieldsAndIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connections.toml")
	s, _ := Load(path)
	if _, err := s.Save(sample("Work")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "password =") || strings.Contains(string(raw), "passphrase") {
		t.Errorf("the file must not have secret fields:\n%s", raw)
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("permissions = %v, want 0600", info.Mode().Perm())
	}
}

func TestListIsSortedByNameIgnoringCase(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "c.toml"))
	for _, n := range []string{"beta", "Alpha", "gamma"} {
		if _, err := s.Save(sample(n)); err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	for _, c := range s.List() {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "Alpha,beta,gamma" {
		t.Errorf("order = %v", names)
	}
}

func TestEditReplacesAndKeepsTheId(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "c.toml"))
	c, _ := s.Save(sample("One"))
	c.Host = "other.example.org"
	if _, err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	if list := s.List(); len(list) != 1 || list[0].Host != "other.example.org" {
		t.Errorf("list = %+v", list)
	}
}

func TestDuplicateNameIsRefused(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "c.toml"))
	if _, err := s.Save(sample("One")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(sample("one")); !errors.Is(err, ErrDuplicateName) {
		t.Errorf("err = %v, want ErrDuplicateName", err)
	}
}

func TestDuplicateMakesFreeNames(t *testing.T) {
	s, _ := Load(filepath.Join(t.TempDir(), "c.toml"))
	c, _ := s.Save(sample("Work"))
	a, err := s.Duplicate(c.ID, "copy")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Duplicate(c.ID, "copy")
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "Work copy" || b.Name != "Work copy 2" || a.ID == c.ID || a.ID == b.ID {
		t.Errorf("copies = %+v, %+v", a, b)
	}
	if a.Host != c.Host || a.KeyFile != c.KeyFile {
		t.Error("a copy must keep the settings")
	}
}

func TestDeleteRemovesFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.toml")
	s, _ := Load(path)
	c, _ := s.Save(sample("One"))
	if err := s.Delete(c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	again, _ := Load(path)
	if len(again.List()) != 0 {
		t.Errorf("list = %+v, want empty", again.List())
	}
}

func TestValidate(t *testing.T) {
	bad := map[string]Connection{
		"no name":      {Protocol: FTP, Host: "h"},
		"no host":      {Name: "n", Protocol: FTP},
		"bad protocol": {Name: "n", Protocol: "smb", Host: "h"},
		"bad port":     {Name: "n", Protocol: FTP, Host: "h", Port: 70000},
		"ftp key":      {Name: "n", Protocol: FTP, Host: "h", Auth: AuthKey, KeyFile: "k"},
		"key no file":  {Name: "n", Protocol: SFTP, Host: "h", Auth: AuthKey},
	}
	for name, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if err := (Connection{Name: "n", Protocol: FTPS, Host: "h"}).Validate(); err != nil {
		t.Errorf("valid connection: %v", err)
	}
}

func TestDamagedFileIsAnErrorAndLeftAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(path, []byte("[[connection]\nname ="), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("want an error for a damaged file")
	}
	if raw, _ := os.ReadFile(path); !strings.HasPrefix(string(raw), "[[connection]") {
		t.Error("the damaged file must not be overwritten by Load")
	}
}

func TestEffectivePortAndSecretKey(t *testing.T) {
	if got := (Connection{Protocol: SFTP}).EffectivePort(); got != 22 {
		t.Errorf("sftp default = %d", got)
	}
	if got := (Connection{Protocol: FTPS}).EffectivePort(); got != 21 {
		t.Errorf("ftps default = %d", got)
	}
	if got := (Connection{Protocol: FTP, Port: 2121}).EffectivePort(); got != 2121 {
		t.Errorf("explicit port = %d", got)
	}
	if k := (Connection{ID: "abc"}).SecretKey(); k != "conn:abc" {
		t.Errorf("secret key = %q", k)
	}
}

func TestSFTPCommandOnlyWithSFTP(t *testing.T) {
	c := Connection{Name: "n", Protocol: FTP, Host: "h", SFTPCommand: "sudo -n sftp-server"}
	if err := c.Validate(); err == nil {
		t.Error("an SFTP command on an FTP connection must be refused")
	}
	c.Protocol = SFTP
	if err := c.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestSMBConnection(t *testing.T) {
	c := Connection{Name: "nas", Protocol: SMB, Host: "nas.lan", User: `HOME\anna`, StartDir: `/daten/projekte/`}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if share, dir := c.SMBTarget(); share != "daten" || dir != "/projekte" {
		t.Errorf("SMBTarget = %q, %q", share, dir)
	}
	if domain, user := c.SMBUser(); domain != "HOME" || user != "anna" {
		t.Errorf("SMBUser = %q, %q", domain, user)
	}
	if got := c.Label(); got != "anna@nas.lan/daten" {
		t.Errorf("Label = %q", got)
	}
	if c.EffectivePort() != 445 {
		t.Errorf("port = %d, want 445", c.EffectivePort())
	}
	if share, dir := (Connection{StartDir: "daten"}).SMBTarget(); share != "daten" || dir != "/" {
		t.Errorf("share only: %q, %q", share, dir)
	}
	noShare := c
	noShare.StartDir = ""
	if err := noShare.Validate(); err == nil {
		t.Error("an SMB connection without a share must be refused")
	}
	key := c
	key.Auth = AuthKey
	key.KeyFile = "k"
	if err := key.Validate(); err == nil {
		t.Error("key login is only for SFTP")
	}
	if got := (Connection{Protocol: SFTP, User: "u", Host: "h"}).Label(); got != "u@h" {
		t.Errorf("Label = %q", got)
	}
}

func TestWebDAVConnection(t *testing.T) {
	c := Connection{Name: "cloud", Protocol: WebDAVS, Host: "cloud.example.org", User: "anna", StartDir: "/remote.php/dav/files/anna"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.EffectivePort() != 443 || (Connection{Protocol: WebDAV}).EffectivePort() != 80 {
		t.Errorf("ports = %d, %d", c.EffectivePort(), (Connection{Protocol: WebDAV}).EffectivePort())
	}
	if !c.IsDAV() || (Connection{Protocol: SFTP}).IsDAV() {
		t.Error("IsDAV is wrong")
	}
	key := c
	key.Auth = AuthKey
	key.KeyFile = "k"
	if key.Validate() == nil {
		t.Error("key login is only for SFTP")
	}
}
