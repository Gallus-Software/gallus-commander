package ui

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/zalando/go-keyring"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"guisan/internal/config"
	"guisan/internal/connections"
	"guisan/internal/ftptest"
	"guisan/internal/sftptest"
)

func requirePosix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the in-process SFTP server serves POSIX paths; run these tests on Linux")
	}
}

// panelState reads panel data on the UI goroutine.
func (ta *testApp) panelState(i int) (remote bool, path string, names []string) {
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() {
		p := ta.a.panels[i]
		remote, path = p.IsRemote(), p.Path()
		for _, e := range p.entries {
			names = append(names, e.Name)
		}
		close(done)
	})
	<-done
	return
}

// findAbove finds text on any row except the last (the function key bar).
func findAbove(ta *testApp, text string) (int, int, bool) {
	_, h := ta.screen.Size()
	for y := 0; y < h-1; y++ {
		if x, _, ok := findTextOnRow(ta.screen, text, y); ok {
			return x, y, true
		}
	}
	return 0, 0, false
}

func (ta *testApp) clickAbove(text string) {
	ta.t.Helper()
	x, y, ok := findAbove(ta, text)
	if !ok {
		ta.t.Fatalf("%q not found on screen:\n%s", text, dumpScreen(ta.screen))
	}
	ta.click(x+1, y)
}

// saveConn stores a connection and, when given, its password.
func (ta *testApp) saveConn(c connections.Connection, password string) connections.Connection {
	ta.t.Helper()
	saved, err := ta.a.conns.Save(c)
	if err != nil {
		ta.t.Fatal(err)
	}
	if password != "" {
		if err := ta.a.secrets.Set(saved.SecretKey(), password); err != nil {
			ta.t.Fatal(err)
		}
	}
	return saved
}

// openSaved opens F2 and connects the first connection of the list.
func (ta *testApp) openSaved() {
	ta.t.Helper()
	ta.key(tcell.KeyF2)
	if !ta.hasModal("connections") {
		ta.t.Fatalf("modals = %v, want the connection manager", ta.modalNames())
	}
	ta.key(tcell.KeyEnter)
}

func sftpConn(srv *sftptest.Server, dir string) connections.Connection {
	return connections.Connection{
		Name: "test sftp", Protocol: connections.SFTP, Host: srv.Host, Port: srv.Port,
		User: sftptest.User, StartDir: dir, Auth: connections.AuthPassword,
	}
}

func withHosts(hostsFile string) func(*Options) {
	return func(o *Options) { o.KnownHostsPath = hostsFile }
}

// ---- SFTP ----

func TestConnectShowsRemoteFilesAndCopiesThemHome(t *testing.T) {
	requirePosix(t)
	srv := sftptest.Start(t)
	hosts := filepath.Join(t.TempDir(), "known_hosts")
	ta := startTestAppOpts(t, config.Default(), withHosts(hosts))
	ta.saveConn(sftpConn(srv, ta.dir), sftptest.Password)
	ta.openSaved()

	// An unknown host key must be shown with its fingerprint and trusted explicitly.
	ta.waitFor("the host key question", func() bool { return ta.hasModal("hostkey") })
	time.Sleep(100 * time.Millisecond) // let the redraw reach the simulated screen
	// The long fingerprint wraps inside the dialog, so only its beginning is checked.
	if fp := ssh.FingerprintSHA256(srv.HostKey.PublicKey()); !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("unexpected fingerprint format %q", fp)
	} else if _, _, ok := findAbove(ta, fp[:14]); !ok {
		t.Errorf("the fingerprint is not shown; screen:\n%s", dumpScreen(ta.screen))
	}
	ta.clickAbove(" Yes ")

	ta.waitFor("the remote listing", func() bool {
		remote, path, names := ta.panelState(0)
		return remote && path == ta.dir && len(names) == 1 && names[0] == "a.txt"
	})
	if remote, _, _ := ta.panelState(1); remote {
		t.Error("the other panel must stay local")
	}
	time.Sleep(100 * time.Millisecond) // let the redraw reach the simulated screen
	if _, _, ok := findAbove(ta, sftptest.User+"@"+srv.Host); !ok {
		t.Error("the panel title should name the server")
	}
	if data, err := os.ReadFile(hosts); err != nil || !strings.Contains(string(data), "ssh-ed25519") {
		t.Errorf("the trusted host key was not stored: %q %v", data, err)
	}

	// Copy a.txt from the server into the local panel on the right.
	target := t.TempDir()
	ta.a.app.QueueUpdateDraw(func() { _ = ta.a.panels[1].SetPath(target, "") })
	ta.sync()
	ta.key(tcell.KeyDown) // from ".." to a.txt
	ta.key(tcell.KeyF5)
	ta.key(tcell.KeyEnter) // accept the preset target: the other panel's directory
	ta.waitFor("the copy", func() bool {
		b, err := os.ReadFile(filepath.Join(target, "a.txt"))
		return err == nil && string(b) == "a"
	})

	// Disconnect: the panel is local again.
	ta.waitFor("the copy dialog to close", func() bool { return len(ta.modalNames()) == 0 })
	ta.key(tcell.KeyF2)
	if !ta.hasModal("connectmenu") {
		t.Fatalf("modals = %v, want the connection menu", ta.modalNames())
	}
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyEnter)
	ta.waitFor("the local panel", func() bool {
		remote, path, _ := ta.panelState(0)
		return !remote && path == ta.dir
	})
}

func TestConnectRefusedWhenHostKeyNotTrusted(t *testing.T) {
	requirePosix(t)
	srv := sftptest.Start(t)
	hosts := filepath.Join(t.TempDir(), "known_hosts")
	ta := startTestAppOpts(t, config.Default(), withHosts(hosts))
	ta.saveConn(sftpConn(srv, ta.dir), sftptest.Password)
	ta.openSaved()
	ta.waitFor("the host key question", func() bool { return ta.hasModal("hostkey") })
	ta.clickAbove(" No ")
	ta.waitFor("the error", func() bool { return ta.hasModal("error") })
	if remote, _, _ := ta.panelState(0); remote {
		t.Error("the panel must stay local when the host key is not trusted")
	}
	if data, _ := os.ReadFile(hosts); len(data) != 0 {
		t.Errorf("an untrusted key must not be stored: %q", data)
	}
}

func TestConnectWarnsWhenHostKeyChanged(t *testing.T) {
	requirePosix(t)
	srv := sftptest.Start(t)
	hosts := filepath.Join(t.TempDir(), "known_hosts")

	// Pretend we know the host under a different key.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	addr := srv.Host + ":" + strconv.Itoa(srv.Port)
	line := knownhosts.Line([]string{knownhosts.Normalize(addr)}, other.PublicKey())
	if err := os.WriteFile(hosts, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ta := startTestAppOpts(t, config.Default(), withHosts(hosts))
	ta.saveConn(sftpConn(srv, ta.dir), sftptest.Password)
	ta.openSaved()
	ta.waitFor("the warning", func() bool { return ta.hasModal("error") })
	if ta.hasModal("hostkey") {
		t.Error("a changed key must not be offered for acceptance")
	}
	time.Sleep(50 * time.Millisecond)
	if _, _, ok := findAbove(ta, "WARNING"); !ok {
		t.Error("the warning is not shown")
	}
	if remote, _, _ := ta.panelState(0); remote {
		t.Error("the panel must stay local")
	}
}

func TestConnectWithWrongPasswordShowsAnError(t *testing.T) {
	requirePosix(t)
	srv := sftptest.Start(t)
	hosts := filepath.Join(t.TempDir(), "known_hosts")
	ta := startTestAppOpts(t, config.Default(), withHosts(hosts))
	ta.saveConn(sftpConn(srv, ta.dir), "wrong-password-xyz")
	ta.openSaved()
	ta.waitFor("the host key question", func() bool { return ta.hasModal("hostkey") })
	ta.clickAbove(" Yes ")
	ta.waitFor("the error", func() bool { return ta.hasModal("error") })
	time.Sleep(50 * time.Millisecond)
	if _, _, ok := findAbove(ta, "wrong-password-xyz"); ok {
		t.Error("the password must never be shown")
	}
}

// ---- FTP and FTPS ----

func ftpConn(srv *ftptest.Server, proto connections.Protocol) connections.Connection {
	return connections.Connection{
		Name: "test " + string(proto), Protocol: proto, Host: srv.Host, Port: srv.Port,
		User: ftptest.User, Auth: connections.AuthPassword,
	}
}

func (ta *testApp) waitForRemoteFile(name string) {
	ta.t.Helper()
	ta.waitFor("the remote listing with "+name, func() bool {
		remote, _, names := ta.panelState(0)
		return remote && len(names) == 1 && names[0] == name
	})
}

func TestPlainFTPWarnsBeforeConnecting(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	if err := os.WriteFile(filepath.Join(srv.Dir, "f.txt"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := startTestApp(t, config.Default())
	ta.saveConn(ftpConn(srv, connections.FTP), ftptest.Password)
	ta.openSaved()
	ta.waitFor("the FTP warning", func() bool { return ta.hasModal("ftpwarning") })
	time.Sleep(100 * time.Millisecond)
	if _, _, ok := findAbove(ta, "Unencrypted FTP"); !ok {
		t.Errorf("the warning text is missing:\n%s", dumpScreen(ta.screen))
	}
	if remote, _, _ := ta.panelState(0); remote {
		t.Fatal("must not be connected before the user agrees")
	}
	ta.clickAbove(" Yes ")
	ta.waitForRemoteFile("f.txt")
}

func TestPlainFTPDeclinedStaysLocalWithoutAnError(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	ta := startTestApp(t, config.Default())
	ta.saveConn(ftpConn(srv, connections.FTP), ftptest.Password)
	ta.openSaved()
	ta.waitFor("the FTP warning", func() bool { return ta.hasModal("ftpwarning") })
	time.Sleep(100 * time.Millisecond)
	ta.clickAbove(" No ")
	ta.waitFor("the dialogs to close", func() bool { return len(ta.modalNames()) == 0 })
	if remote, _, _ := ta.panelState(0); remote {
		t.Error("the panel must stay local")
	}
}

func TestFTPSAsksAboutUnknownCertificateAndPinsIt(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	if err := os.WriteFile(filepath.Join(srv.Dir, "s.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := startTestApp(t, config.Default())
	saved := ta.saveConn(ftpConn(srv, connections.FTPS), ftptest.Password)
	ta.openSaved()
	ta.waitFor("the certificate question", func() bool { return ta.hasModal("certask") })
	time.Sleep(100 * time.Millisecond)
	if _, _, ok := findAbove(ta, "SHA256:"); !ok {
		t.Errorf("the fingerprint is not shown:\n%s", dumpScreen(ta.screen))
	}
	if _, _, ok := findAbove(ta, "Unencrypted"); ok {
		t.Error("FTPS must not show the plain FTP warning")
	}
	ta.clickAbove(" Yes ")
	ta.waitForRemoteFile("s.txt")

	// The accepted certificate is remembered with the connection.
	ta.waitFor("the pinned fingerprint", func() bool {
		c, err := ta.a.conns.Get(saved.ID)
		return err == nil && strings.HasPrefix(c.TrustedCert, "SHA256:")
	})

	// Disconnect and connect again: no question this time.
	ta.key(tcell.KeyF2)
	ta.typeText("3") // new / switch to local / disconnect
	ta.waitFor("the local panel", func() bool { remote, _, _ := ta.panelState(0); return !remote })
	ta.openSaved()
	ta.waitForRemoteFile("s.txt")
	if ta.hasModal("certask") {
		t.Error("a pinned certificate must not be asked about again")
	}
}

func TestFTPSDeclinedCertificateShowsAnError(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	ta := startTestApp(t, config.Default())
	saved := ta.saveConn(ftpConn(srv, connections.FTPS), ftptest.Password)
	ta.openSaved()
	ta.waitFor("the certificate question", func() bool { return ta.hasModal("certask") })
	time.Sleep(100 * time.Millisecond)
	ta.clickAbove(" No ")
	ta.waitFor("the error", func() bool { return ta.hasModal("error") })
	if c, _ := ta.a.conns.Get(saved.ID); c.TrustedCert != "" {
		t.Error("a declined certificate must not be pinned")
	}
	if remote, _, _ := ta.panelState(0); remote {
		t.Error("the panel must stay local")
	}
}

func TestMissingPasswordIsAskedAndCanBeSaved(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	if err := os.WriteFile(filepath.Join(srv.Dir, "p.txt"), []byte("p"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := startTestApp(t, config.Default())
	c := ftpConn(srv, connections.FTPS)
	c.TrustedCert = "" // asked below
	saved := ta.saveConn(c, "")
	ta.openSaved()
	ta.waitFor("the password question", func() bool { return ta.hasModal("passwordask") })
	ta.typeText(ftptest.Password)
	ta.key(tcell.KeyEnter)
	ta.waitFor("the certificate question", func() bool { return ta.hasModal("certask") })
	time.Sleep(100 * time.Millisecond)
	ta.clickAbove(" Yes ")
	ta.waitForRemoteFile("p.txt")
	ta.waitFor("the password to be stored", func() bool {
		return ta.a.secrets.(*memSecrets).has(saved.SecretKey())
	})
}

func TestFTPAnonymousNeedsNoPassword(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	ta := startTestApp(t, config.Default())
	c := ftpConn(srv, connections.FTP)
	c.User = ""
	ta.saveConn(c, "")
	ta.openSaved()
	ta.waitFor("the FTP warning", func() bool { return ta.hasModal("ftpwarning") })
	if ta.hasModal("passwordask") {
		t.Error("an anonymous login must not ask for a password")
	}
}

// ---- the manager and the form ----

func TestConnectionManagerListsAndClosesWithEscape(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF2)
	if !ta.hasModal("connections") {
		t.Fatalf("modals = %v, want the manager", ta.modalNames())
	}
	time.Sleep(50 * time.Millisecond)
	if _, _, ok := findAbove(ta, "No connection saved yet"); !ok {
		t.Errorf("the empty hint is missing:\n%s", dumpScreen(ta.screen))
	}
	ta.key(tcell.KeyEscape)
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v, want none", ta.modalNames())
	}

	ta.saveConn(connections.Connection{Name: "Alpha", Protocol: connections.FTPS, Host: "alpha.example", User: "u"}, "")
	ta.saveConn(connections.Connection{Name: "Beta", Protocol: connections.SFTP, Host: "beta.example", Port: 2222, User: "v"}, "")
	ta.key(tcell.KeyF2)
	time.Sleep(50 * time.Millisecond)
	for _, want := range []string{"Alpha", "FTPS", "u@alpha.example", "Beta", "SFTP", "v@beta.example:2222"} {
		if _, _, ok := findAbove(ta, want); !ok {
			t.Errorf("%q missing in the list:\n%s", want, dumpScreen(ta.screen))
		}
	}
}

func TestCreateConnectionWithTheFormSavesItAndItsPassword(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF2)
	ta.key(tcell.KeyInsert)
	if !ta.hasModal("connectform") {
		t.Fatalf("modals = %v, want the form", ta.modalNames())
	}
	ta.typeText("My server")
	ta.key(tcell.KeyTab) // protocol
	ta.key(tcell.KeyTab) // host
	ta.typeText("files.example.org")
	ta.key(tcell.KeyTab) // port keeps its default
	ta.key(tcell.KeyTab) // user
	ta.typeText("anna")
	ta.key(tcell.KeyTab) // login method
	ta.key(tcell.KeyTab) // key file
	ta.key(tcell.KeyTab) // password
	ta.typeText("pa ss")
	for i := 0; i < 5; i++ { // start directory, SFTP command, save connection, save password -> Connect
		ta.key(tcell.KeyTab)
	}
	ta.key(tcell.KeyTab) // Save
	ta.key(tcell.KeyEnter)

	list := ta.a.conns.List()
	if len(list) != 1 {
		t.Fatalf("saved connections = %+v, want one; modals %v", list, ta.modalNames())
	}
	c := list[0]
	if c.Name != "My server" || c.Host != "files.example.org" || c.User != "anna" || c.Protocol != connections.SFTP || c.Port != 22 {
		t.Errorf("saved %+v", c)
	}
	ta.waitFor("the password in the store", func() bool {
		pw, err := ta.a.secrets.Get(c.SecretKey())
		return err == nil && pw == "pa ss"
	})
	if !ta.hasModal("connections") {
		t.Errorf("modals = %v, want the manager again", ta.modalNames())
	}
}

func TestFormRejectsBadPortAndMissingHost(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF2)
	ta.key(tcell.KeyInsert)
	ta.typeText("x")
	for i := 0; i < 2; i++ { // protocol, host
		ta.key(tcell.KeyTab)
	}
	ta.typeText("h")
	ta.key(tcell.KeyTab) // port, default "22"
	ta.key(tcell.KeyBackspace2)
	ta.key(tcell.KeyBackspace2)
	ta.typeText("70000")
	for i := 0; i < 9; i++ { // -> Connect
		ta.key(tcell.KeyTab)
	}
	ta.key(tcell.KeyEnter)
	if !ta.hasModal("error") || !ta.hasModal("connectform") {
		t.Errorf("modals = %v, want the form and a port error", ta.modalNames())
	}
	if n := len(ta.a.conns.List()); n != 0 {
		t.Errorf("%d connections saved, want none", n)
	}
}

func TestEditChangesAConnectionAndKeepsItsPassword(t *testing.T) {
	ta := startTestApp(t, config.Default())
	saved := ta.saveConn(connections.Connection{Name: "Old", Protocol: connections.FTPS, Host: "old.example", User: "u", Port: 21}, "keepme")
	ta.key(tcell.KeyF2)
	ta.key(tcell.KeyF4)
	if !ta.hasModal("connectform") {
		t.Fatalf("modals = %v, want the form", ta.modalNames())
	}
	ta.typeText(" renamed")   // the name field has the focus and keeps its text
	for i := 0; i < 12; i++ { // -> Save (no "save connection" box when editing)
		ta.key(tcell.KeyTab)
	}
	ta.key(tcell.KeyEnter)
	c, err := ta.a.conns.Get(saved.ID)
	if err != nil || c.Name != "Old renamed" {
		t.Errorf("connection = %+v, %v; want the new name with the same id", c, err)
	}
	time.Sleep(100 * time.Millisecond)
	if pw, err := ta.a.secrets.Get(saved.SecretKey()); err != nil || pw != "keepme" {
		t.Errorf("an empty password field must keep the stored password; got %q, %v", pw, err)
	}
}

func TestDuplicateAndDeleteConnection(t *testing.T) {
	ta := startTestApp(t, config.Default())
	saved := ta.saveConn(connections.Connection{Name: "Work", Protocol: connections.SFTP, Host: "w.example", User: "u"}, "pw1")
	ta.key(tcell.KeyF2)
	ta.key(tcell.KeyF5)
	list := ta.a.conns.List()
	if len(list) != 2 || list[1].Name != "Work copy" {
		t.Fatalf("after duplicate: %+v", list)
	}
	copyKey := list[1].SecretKey()
	ta.waitFor("the copied password", func() bool {
		pw, err := ta.a.secrets.Get(copyKey)
		return err == nil && pw == "pw1"
	})

	// The copy is selected; delete it after the confirmation.
	ta.key(tcell.KeyDelete)
	if !ta.hasModal("connectionsdelete") {
		t.Fatalf("modals = %v, want the delete question", ta.modalNames())
	}
	time.Sleep(50 * time.Millisecond)
	ta.clickAbove(" Yes ")
	if list := ta.a.conns.List(); len(list) != 1 || list[0].ID != saved.ID {
		t.Errorf("after delete: %+v", list)
	}
	ta.waitFor("the copied password to go", func() bool { return !ta.a.secrets.(*memSecrets).has(copyKey) })
	if !ta.a.secrets.(*memSecrets).has(saved.SecretKey()) {
		t.Error("the original's password must stay")
	}
}

func TestDeleteQuestionDefaultsToNo(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.saveConn(connections.Connection{Name: "Keep", Protocol: connections.SFTP, Host: "k.example", User: "u"}, "")
	ta.key(tcell.KeyF2)
	ta.key(tcell.KeyDelete)
	ta.key(tcell.KeyEnter) // the preselected answer
	if n := len(ta.a.conns.List()); n != 1 {
		t.Errorf("%d connections left, want the one kept by the default answer", n)
	}
}

func TestProtocolChangeFollowsTheDefaultPort(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF2)
	ta.key(tcell.KeyInsert)
	ta.key(tcell.KeyTab) // protocol drop-down
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyEnter) // FTP
	time.Sleep(50 * time.Millisecond)
	if _, _, ok := findAbove(ta, "FTP"); !ok {
		t.Fatalf("FTP not selected:\n%s", dumpScreen(ta.screen))
	}
	_, y, ok := findAbove(ta, "Port:")
	if !ok {
		t.Fatalf("no port field:\n%s", dumpScreen(ta.screen))
	}
	if row := rowText(ta.screen, y); !strings.Contains(row, "21") {
		t.Errorf("port row = %q, want 21 after choosing FTP", row)
	}
}

// rowText returns the text of one screen row.
func rowText(screen tcell.SimulationScreen, y int) string {
	cells, w, _ := screen.GetContents()
	var b strings.Builder
	for x := 0; x < w; x++ {
		if c := cells[y*w+x]; len(c.Runes) > 0 {
			b.WriteRune(c.Runes[0])
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func TestManagerClosedByEscapeFromTheForm(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF2)
	ta.key(tcell.KeyInsert)
	ta.key(tcell.KeyEscape)
	if !ta.hasModal("connections") || ta.hasModal("connectform") {
		t.Errorf("modals = %v, want the manager back", ta.modalNames())
	}
}

// ---- the password store ----

func TestMasterPasswordIsAskedForTheEncryptedFile(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	ta := startTestAppOpts(t, config.Default(), func(o *Options) {
		o.Secrets = nil
		o.SecretsPath = filepath.Join(t.TempDir(), "secrets.enc")
	})
	done := make(chan error, 1)
	go func() { done <- ta.a.secretStore().Set("k", "v") }()
	ta.waitFor("the master password dialog", func() bool { return ta.hasModal("master") })
	time.Sleep(100 * time.Millisecond)
	if _, _, ok := findAbove(ta, "no keyring"); !ok {
		t.Errorf("the explanation is missing:\n%s", dumpScreen(ta.screen))
	}
	ta.typeText("master-pw")
	ta.key(tcell.KeyTab)
	ta.typeText("other")
	ta.key(tcell.KeyEnter)
	if !ta.hasModal("mastererror") {
		t.Fatalf("modals = %v, want a mismatch message", ta.modalNames())
	}
	ta.key(tcell.KeyEnter) // close the message
	ta.key(tcell.KeyBackspace2)
	ta.key(tcell.KeyBackspace2)
	ta.key(tcell.KeyBackspace2)
	ta.key(tcell.KeyBackspace2)
	ta.key(tcell.KeyBackspace2)
	ta.typeText("master-pw")
	ta.key(tcell.KeyEnter)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Set: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the store did not accept the password")
	}
}

// ---- switching between the local computer and a connection ----

func connectPlainFTP(t *testing.T) (*testApp, string) {
	t.Helper()
	srv := ftptest.Start(t, ftptest.Plain)
	if err := os.WriteFile(filepath.Join(srv.Dir, "f.txt"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := startTestApp(t, config.Default())
	ta.saveConn(ftpConn(srv, connections.FTP), ftptest.Password)
	ta.openSaved()
	ta.waitFor("the FTP warning", func() bool { return ta.hasModal("ftpwarning") })
	time.Sleep(100 * time.Millisecond)
	ta.clickAbove(" Yes ")
	ta.waitForRemoteFile("f.txt")
	return ta, srv.Host
}

func TestAltLSwitchesToLocalAndBackWithoutReconnecting(t *testing.T) {
	ta, _ := connectPlainFTP(t)
	remoteFS := ta.a.panels[0].FS()

	ta.altKey('l')
	remote, path, _ := ta.panelState(0)
	if remote || path != ta.dir {
		t.Fatalf("after Alt+L: remote = %v, path = %q; want the local start directory %q", remote, path, ta.dir)
	}
	if ta.a.parked[0].fs != remoteFS {
		t.Error("the connection is not parked")
	}
	if _, _, ok := findAbove(ta, "⇄"); !ok {
		t.Errorf("the panel title does not show the parked connection:\n%s", dumpScreen(ta.screen))
	}

	ta.altKey('l')
	ta.waitForRemoteFile("f.txt")
	if ta.a.panels[0].FS() != remoteFS {
		t.Error("a new connection was made instead of picking up the parked one")
	}
	if ta.a.parked[0].fs != nil {
		t.Error("the connection is still parked")
	}
}

func TestAltLWithoutAConnectionTellsSo(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.altKey('l')
	if !ta.hasModal("info") {
		t.Errorf("modals = %v, want an information", ta.modalNames())
	}
}

func TestDisconnectWithAParkedConnectionClosesIt(t *testing.T) {
	ta, _ := connectPlainFTP(t)
	ta.altKey('l')
	ta.key(tcell.KeyF2) // menu: back / new / disconnect
	if !ta.hasModal("connectmenu") {
		t.Fatalf("modals = %v, want the connection menu", ta.modalNames())
	}
	ta.typeText("3") // Disconnect
	ta.waitFor("the connection to be dropped", func() bool { return ta.a.parked[0].fs == nil })
	if remote, _, _ := ta.panelState(0); remote {
		t.Error("the panel must stay local")
	}
}
