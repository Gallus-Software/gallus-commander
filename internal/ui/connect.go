package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/connections"
	"guisan/internal/secrets"
	"guisan/internal/vfs"
)

// restorePoint is where a panel returns to after disconnecting.
type restorePoint struct {
	fs   vfs.FS
	path string
}

// errDeclined is returned when the user answered "no" or cancelled a question
// during connecting; it ends the attempt without an error message.
var errDeclined = errors.New("declined by the user")

// connectRequest is everything needed to open one connection.
type connectRequest struct {
	conn connections.Connection
	// saved is true when conn is stored in the connection list, so that its
	// password may be read from and written to the password store.
	saved bool
	// password was typed in the form; it is used instead of a stored one.
	password    string
	hasPassword bool
	// startPath replaces the start directory of the connection for this
	// connection only (the hotlist opens a connection at a given place).
	startPath string
	// savePassword asks to store a typed password after a successful login.
	savePassword bool
}

// showConnect is F2: the list of saved connections, or, when the panel is
// connected already, a small menu to open the list or to disconnect.
func (a *App) showConnect() {
	panel := a.panels[a.active]
	parked := a.parked[a.active].fs != nil
	if !panel.IsRemote() && !parked {
		a.showConnections()
		return
	}
	list := tview.NewList().ShowSecondaryText(false)
	list.SetBorder(true).SetTitle(" " + a.tr.T("connect.menu.title") + " ")
	n := 0
	item := func(text string, action func()) {
		n++
		list.AddItem(text, "", rune('0'+n), func() {
			a.closeModal("connectmenu")
			action()
		})
	}
	if parked {
		item(a.tr.T("connect.menu.back", labelOf(a.parked[a.active].fs)), func() { a.toggleLocal(a.active) })
	}
	item(a.tr.T("connect.menu.new"), a.showConnections)
	if panel.IsRemote() {
		item(a.tr.T("connect.menu.local"), func() { a.toggleLocal(a.active) })
	}
	item(a.tr.T("connect.menu.disconnect"), func() { a.disconnect(a.active) })
	list.SetDoneFunc(func() { a.closeModal("connectmenu") })
	a.showModal("connectmenu", centered(list, 56, n+2), list)
}

// labelOf names a file system for display, for example user@host.
func labelOf(fsys vfs.FS) string {
	if l, ok := fsys.(vfs.Labeler); ok {
		return l.Label()
	}
	return fsys.ID()
}

// toggleLocal (Alt+L) switches a panel between the local computer and its
// open connection without closing the connection: the connection is parked
// while the local side is shown and picked up again on the next call.
func (a *App) toggleLocal(index int) {
	a.leaveArchives(index)
	panel := a.panels[index]
	switch {
	case panel.IsRemote():
		back := a.restore[index]
		if back.fs == nil {
			back = a.localHome()
		}
		a.parked[index] = restorePoint{fs: panel.FS(), path: panel.Path()}
		a.restore[index] = restorePoint{}
		if err := panel.SetFS(back.fs, back.path); err != nil {
			a.showError(err)
		}
	case a.parked[index].fs != nil:
		p := a.parked[index]
		a.parked[index] = restorePoint{}
		a.restore[index] = restorePoint{fs: panel.FS(), path: panel.Path()}
		if err := panel.SetFS(p.fs, p.path); err != nil {
			a.showError(err)
		}
	default:
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("connect.noparked"))
		return
	}
	a.showParkedHint(index)
	a.updateStatus()
}

// localHome is the start point on the local computer.
func (a *App) localHome() restorePoint {
	back := restorePoint{fs: a.local, path: "/"}
	if home, err := a.local.Home(); err == nil {
		back.path = home
	}
	return back
}

// showParkedHint tells the panel which connection waits in the background.
func (a *App) showParkedHint(index int) {
	hint := ""
	if p := a.parked[index]; p.fs != nil {
		hint = labelOf(p.fs)
	}
	a.panels[index].SetParkedHint(hint)
}

// dropParked closes the connection that waits in the background, if any.
func (a *App) dropParked(index int) {
	if p := a.parked[index]; p.fs != nil {
		a.parked[index] = restorePoint{}
		a.closeAsync(p.fs)
		a.showParkedHint(index)
	}
}

// secretStore returns the password store, opening it on first use. It may
// wait for the system keyring, so call it from a goroutine.
func (a *App) secretStore() secrets.Store {
	a.secretsMu.Lock()
	defer a.secretsMu.Unlock()
	if a.secrets == nil {
		a.secrets = secrets.Open(a.secretsPath, a.askMasterPassword)
	}
	return a.secrets
}

// secretsAsync runs work with the password store in the background and shows
// a failure in a dialog.
func (a *App) secretsAsync(work func(secrets.Store) error) {
	go func() {
		if err := work(a.secretStore()); err != nil {
			a.app.QueueUpdateDraw(func() { a.showSecretsError(err) })
		}
	}()
}

func (a *App) showSecretsError(err error) {
	switch {
	case errors.Is(err, secrets.ErrWrongPassword):
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("secrets.wrongpassword"))
	case errors.Is(err, secrets.ErrCancelled):
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("secrets.cancelled"))
	default:
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("connections.secret.error", err.Error()))
	}
}

// connectPanel connects in the background and, on success, shows the server
// in the panel.
func (a *App) connectPanel(index int, req connectRequest) {
	ctx, cancel := context.WithCancel(context.Background())
	var cancelled atomic.Bool

	modal := tview.NewModal().
		SetText(a.tr.T("connect.connecting", req.conn.Label())).
		AddButtons([]string{a.tr.T("button.cancel")})
	modal.SetTitle(" " + a.tr.T("connect.title") + " ").SetBorder(true)
	modal.SetDoneFunc(func(int, string) {
		cancelled.Store(true)
		cancel()
	})
	a.showModal("connecting", modal, modal)

	go func() {
		defer cancel()
		fsys, dir, err := a.dial(ctx, req)
		a.app.QueueUpdateDraw(func() {
			// Dialogs of the attempt may still be open.
			for _, name := range []string{"hostkey", "passphrase", "certask", "passwordask", "ftpwarning", "httpwarning"} {
				a.closeModal(name)
			}
			a.closeModal("connecting")
			if cancelled.Load() {
				if fsys != nil {
					a.closeAsync(fsys)
				}
				return
			}
			if err != nil {
				a.showConnectError(err)
				return
			}
			a.attach(index, fsys, dir)
		})
	}()
}

// dial opens the connection. It runs in a goroutine and may ask the user
// questions through dialogs.
func (a *App) dial(ctx context.Context, req connectRequest) (vfs.FS, string, error) {
	c := req.conn
	secret := ""
	if req.hasPassword {
		secret = req.password
	} else if req.saved {
		stored, err := a.secretStore().Get(c.SecretKey())
		switch {
		case err == nil:
			secret = stored
		case !errors.Is(err, secrets.ErrNotFound):
			return nil, "", err
		}
	}
	anonymous := c.User == "" && c.Protocol != connections.SFTP
	if c.Protocol == connections.FTP || c.Protocol == connections.FTPS {
		anonymous = c.User == "" || c.User == "anonymous"
	}
	askedAndSave := false
	if secret == "" && !anonymous && c.Auth != connections.AuthKey {
		text, save, ok := a.askPassword(ctx, c, req.saved)
		if !ok {
			return nil, "", errDeclined
		}
		secret, askedAndSave = text, save
		req.hasPassword = true
		req.savePassword = save
	}

	var (
		fsys vfs.FS
		err  error
	)
	switch c.Protocol {
	case connections.SFTP:
		fsys, err = a.dialSFTP(ctx, c, secret)
	case connections.SMB:
		fsys, err = a.dialSMB(ctx, c, secret)
	case connections.WebDAV, connections.WebDAVS:
		fsys, err = a.dialWebDAV(ctx, c, secret)
	default:
		fsys, err = a.dialFTP(ctx, c, secret)
	}
	if err != nil {
		return nil, "", err
	}

	// Remember what the user asked to remember; a failure here does not end
	// the connection but is reported.
	if req.saved && req.hasPassword && secret != "" && (req.savePassword || askedAndSave) {
		key := c.SecretKey()
		a.secretsAsync(func(s secrets.Store) error { return s.Set(key, secret) })
	}
	if f, ok := fsys.(*vfs.FTP); ok && req.saved {
		if fp := f.AcceptedCert(); fp != "" && fp != c.TrustedCert {
			c.TrustedCert = fp
			if _, err := a.conns.Save(c); err != nil {
				a.app.QueueUpdateDraw(func() {
					a.showMessage("error", a.tr.T("error.title"), a.tr.T("connections.save.error", err.Error()))
				})
			}
		}
	}

	dir := c.StartDir
	if c.Protocol == connections.SMB {
		_, dir = c.SMBTarget()
	}
	if c.IsDAV() {
		dir = "/" // the start directory names the collection that is the top
	}
	if req.startPath != "" {
		dir = req.startPath
	}
	if dir == "" {
		dir, err = fsys.Home()
		if err != nil {
			a.closeAsync(fsys)
			return nil, "", fmt.Errorf("find start directory: %w", err)
		}
	}
	return fsys, dir, nil
}

func (a *App) dialSFTP(ctx context.Context, c connections.Connection, secret string) (vfs.FS, error) {
	cfg := vfs.SFTPConfig{
		Host: c.Host, Port: c.EffectivePort(), User: c.User,
		KnownHosts: a.knownHosts,
		Confirm:    func(info vfs.HostKeyInfo) bool { return a.confirmHostKey(ctx, info) },
	}
	if c.Auth == connections.AuthKey {
		cfg.KeyFile = c.KeyFile
		used := false
		cfg.AskPassphrase = func(keyFile string) (string, bool) {
			if secret != "" && !used { // the stored passphrase, once
				used = true
				return secret, true
			}
			return a.askPassphrase(ctx, keyFile)
		}
	} else {
		cfg.Password = secret
	}
	cfg.Command = c.SFTPCommand
	s, err := vfs.DialSFTP(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (a *App) dialSMB(ctx context.Context, c connections.Connection, secret string) (vfs.FS, error) {
	domain, user := c.SMBUser()
	share, _ := c.SMBTarget()
	s, err := vfs.DialSMB(ctx, vfs.SMBConfig{
		Host: c.Host, Port: c.EffectivePort(), User: user, Password: secret, Domain: domain, Share: share,
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (a *App) dialWebDAV(ctx context.Context, c connections.Connection, secret string) (vfs.FS, error) {
	if c.Protocol == connections.WebDAV && !a.confirmPlainHTTP(ctx, c.Host) {
		return nil, errDeclined
	}
	d, err := vfs.DialWebDAV(ctx, vfs.WebDAVConfig{
		Host: c.Host, Port: c.EffectivePort(), TLS: c.Protocol == connections.WebDAVS,
		User: c.User, Password: secret, BasePath: c.StartDir,
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (a *App) dialFTP(ctx context.Context, c connections.Connection, secret string) (vfs.FS, error) {
	cfg := vfs.FTPConfig{
		Host: c.Host, Port: c.EffectivePort(), User: c.User, Password: secret,
		TrustedCert: c.TrustedCert,
		ConfirmCert: func(info vfs.CertInfo) bool { return a.confirmCert(ctx, info) },
	}
	switch c.Protocol {
	case connections.FTPS:
		cfg.TLS = vfs.TLSExplicit
		if cfg.Port == 990 {
			cfg.TLS = vfs.TLSImplicit
		}
	default:
		if !a.confirmPlainFTP(ctx, c.Host) {
			return nil, errDeclined
		}
	}
	f, err := vfs.DialFTP(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// attach shows a connected file system in a panel.
func (a *App) attach(index int, fsys vfs.FS, dir string) {
	a.leaveArchives(index)
	panel := a.panels[index]
	old := panel.FS()
	a.dropParked(index) // a new connection replaces the one in the background
	if panel.IsRemote() {
		a.closeAsync(old)
	} else {
		a.restore[index] = restorePoint{fs: old, path: panel.Path()}
	}
	if err := panel.SetFS(fsys, dir); err != nil {
		a.showError(err)
	}
	a.updateStatus()
}

// disconnect returns a panel to the local file system.
func (a *App) disconnect(index int) {
	a.leaveArchives(index)
	panel := a.panels[index]
	if !panel.IsRemote() {
		a.dropParked(index) // "Disconnect" with a connection in the background closes that one
		return
	}
	old := panel.FS()
	back := a.restore[index]
	if back.fs == nil {
		back = a.localHome()
	}
	a.restore[index] = restorePoint{}
	if err := panel.SetFS(back.fs, back.path); err != nil {
		a.showError(err)
	}
	a.closeAsync(old)
	a.updateStatus()
}

// closeAsync closes a file system in the background; closing a dead
// connection can take a while.
func (a *App) closeAsync(fsys vfs.FS) {
	closer, ok := fsys.(io.Closer)
	if !ok {
		return
	}
	go func() {
		if err := closer.Close(); err != nil {
			a.app.QueueUpdateDraw(func() { a.showOpError(err) })
		}
	}()
}

// closeAll closes every open connection, waiting a short while at most.
func (a *App) closeAll() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.closeArchives()
		var all []vfs.FS
		for i, p := range a.panels {
			all = append(all, p.FS(), a.parked[i].fs)
			for _, frame := range a.archives[i] {
				all = append(all, frame.host) // the file system under an archive
			}
		}
		for _, fsys := range all {
			if closer, ok := fsys.(io.Closer); ok {
				_ = closer.Close() // leaving the program; nothing useful can be done about a failure
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (a *App) showConnectError(err error) {
	var changed *vfs.HostKeyChangedError
	switch {
	case errors.Is(err, errDeclined) || errors.Is(err, context.Canceled):
		// The user ended the attempt; nothing to report.
	case errors.As(err, &changed):
		a.showMessage("error", a.tr.T("error.title"),
			a.tr.T("connect.hostkey.changed", changed.Host, changed.Fingerprint, changed.KnownHosts))
	case errors.Is(err, vfs.ErrHostKeyRejected):
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("connect.hostkey.rejected"))
	case errors.Is(err, vfs.ErrCertRejected):
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("connect.cert.rejected"))
	case errors.Is(err, secrets.ErrWrongPassword), errors.Is(err, secrets.ErrCancelled):
		a.showSecretsError(err)
	default:
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("connect.error", err.Error()))
	}
}

// ask shows a dialog from a connection goroutine and waits for the answer or
// for the attempt to be cancelled. build creates the dialog, calls reply with
// the answer and must close it itself.
func ask[T any](a *App, ctx context.Context, build func(reply func(T))) (T, bool) {
	answer := make(chan T, 1)
	a.app.QueueUpdateDraw(func() { build(func(v T) { answer <- v }) })
	select {
	case v := <-answer:
		return v, true
	case <-ctx.Done():
		var zero T
		return zero, false
	}
}

// yesNo asks a question whose default answer is "No".
func (a *App) yesNo(ctx context.Context, name, title, text string) bool {
	yes, ok := ask(a, ctx, func(reply func(bool)) {
		modal := tview.NewModal().
			SetText(text).
			AddButtons([]string{a.tr.T("button.yes"), a.tr.T("button.no")})
		modal.SetFocus(1)
		modal.SetTitle(" " + title + " ").SetBorder(true)
		modal.SetDoneFunc(func(index int, _ string) {
			a.closeModal(name)
			reply(index == 0)
		})
		a.showModal(name, modal, modal)
	})
	return ok && yes
}

// confirmHostKey asks whether to trust an unknown SSH host key.
func (a *App) confirmHostKey(ctx context.Context, info vfs.HostKeyInfo) bool {
	return a.yesNo(ctx, "hostkey", a.tr.T("connect.hostkey.title"),
		a.tr.T("connect.hostkey.unknown", info.Host, info.Type, info.Fingerprint))
}

// confirmCert asks whether to trust an FTPS certificate that cannot be verified.
func (a *App) confirmCert(ctx context.Context, info vfs.CertInfo) bool {
	return a.yesNo(ctx, "certask", a.tr.T("connect.cert.title"),
		a.tr.T("connect.cert.unknown", info.Host, info.Reason.Error(), info.Fingerprint))
}

// confirmPlainFTP warns that plain FTP is not encrypted.
func (a *App) confirmPlainHTTP(ctx context.Context, host string) bool {
	return a.yesNo(ctx, "httpwarning", a.tr.T("connect.http.warning.title"), a.tr.T("connect.http.warning", host))
}

func (a *App) confirmPlainFTP(ctx context.Context, host string) bool {
	return a.yesNo(ctx, "ftpwarning", a.tr.T("connect.ftp.warning.title"), a.tr.T("connect.ftp.warning", host))
}

// formEnter makes Enter in a text field confirm the form at once.
func formEnter(form *tview.Form, submit func()) {
	form.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyEnter {
			if item, _ := form.GetFocusedItemIndex(); item >= 0 {
				submit()
				return nil
			}
		}
		return ev
	})
}

// askPassphrase is called from the connection goroutine when a key file is
// encrypted and no passphrase is stored.
func (a *App) askPassphrase(ctx context.Context, keyFile string) (string, bool) {
	type reply struct {
		text string
		ok   bool
	}
	r, ok := ask(a, ctx, func(send func(reply)) {
		form := tview.NewForm()
		form.AddPasswordField(a.tr.T("connect.passphrase"), "", 40, '*', nil)
		submit := func() {
			text := form.GetFormItem(0).(*tview.InputField).GetText()
			a.closeModal("passphrase")
			send(reply{text, true})
		}
		cancel := func() {
			a.closeModal("passphrase")
			send(reply{})
		}
		form.AddButton(a.tr.T("button.ok"), submit)
		form.AddButton(a.tr.T("button.cancel"), cancel)
		form.SetCancelFunc(cancel)
		formEnter(form, submit)
		form.SetBorder(true).SetTitle(" " + a.tr.T("connect.passphrase.title", keyFile) + " ")
		a.showModal("passphrase", centered(form, 72, 9), form)
	})
	return r.text, ok && r.ok
}

// askPassword asks for the login password of a connection. When the
// connection is saved it offers to remember the password.
func (a *App) askPassword(ctx context.Context, c connections.Connection, canSave bool) (text string, save, ok bool) {
	type reply struct {
		text string
		save bool
		ok   bool
	}
	r, got := ask(a, ctx, func(send func(reply)) {
		form := tview.NewForm()
		form.AddPasswordField(a.tr.T("connect.password.ask"), "", 40, '*', nil)
		if canSave {
			form.AddCheckbox(a.tr.T("connect.savepw"), true, nil)
		}
		submit := func() {
			pw := form.GetFormItem(0).(*tview.InputField).GetText()
			saveIt := canSave && form.GetFormItem(1).(*tview.Checkbox).IsChecked()
			a.closeModal("passwordask")
			send(reply{pw, saveIt, true})
		}
		cancel := func() {
			a.closeModal("passwordask")
			send(reply{})
		}
		form.AddButton(a.tr.T("button.ok"), submit)
		form.AddButton(a.tr.T("button.cancel"), cancel)
		form.SetCancelFunc(cancel)
		formEnter(form, submit)
		form.SetBorder(true).SetTitle(" " + a.tr.T("connect.password.title", c.User+"@"+c.Host) + " ")
		height := 9
		if canSave {
			height = 10
		}
		a.showModal("passwordask", centered(form, 72, height), form)
	})
	return r.text, r.save, got && r.ok
}

// askMasterPassword is the password callback of the encrypted secret file. It
// runs in a goroutine and waits for the answer.
func (a *App) askMasterPassword(create bool) (string, error) {
	type reply struct {
		text string
		ok   bool
	}
	r, _ := ask(a, context.Background(), func(send func(reply)) {
		form := tview.NewForm()
		form.AddPasswordField(a.tr.T("secrets.master.password"), "", 30, '*', nil)
		if create {
			form.AddPasswordField(a.tr.T("secrets.master.repeat"), "", 30, '*', nil)
		}
		field := func(i int) string { return form.GetFormItem(i).(*tview.InputField).GetText() }
		submit := func() {
			switch {
			case field(0) == "":
				a.showMessage("mastererror", a.tr.T("error.title"), a.tr.T("secrets.master.empty"))
				return
			case create && field(0) != field(1):
				a.showMessage("mastererror", a.tr.T("error.title"), a.tr.T("secrets.master.mismatch"))
				return
			}
			text := field(0)
			a.closeModal("master")
			send(reply{text, true})
		}
		cancel := func() {
			a.closeModal("master")
			send(reply{})
		}
		form.AddButton(a.tr.T("button.ok"), submit)
		form.AddButton(a.tr.T("button.cancel"), cancel)
		form.SetCancelFunc(cancel)
		formEnter(form, submit)

		textKey, height := "secrets.master.ask", 11
		if create {
			textKey, height = "secrets.master.create", 15
		}
		info := tview.NewTextView().SetText(a.tr.T(textKey))
		info.SetWordWrap(true)
		box := tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(info, 4, 0, false).
			AddItem(form, 0, 1, true)
		box.SetBorder(true).SetTitle(" " + a.tr.T("secrets.master.title") + " ")
		a.showModal("master", centered(box, 72, height), form)
		a.modals[len(a.modals)-1].bounds = box
	})
	if !r.ok {
		return "", secrets.ErrCancelled
	}
	return r.text, nil
}
