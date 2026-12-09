// Package ui contains the panels, menus and dialogs of Gallus-Commander.
package ui

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/compare"
	"guisan/internal/config"
	"guisan/internal/connections"
	"guisan/internal/custom"
	"guisan/internal/hotlist"
	"guisan/internal/i18n"
	"guisan/internal/secrets"
	"guisan/internal/vfs"
)

const mainPage = "main"

// Options carries the start-up state handed over by main.
type Options struct {
	// StartDirs are the directories of the left and right panel.
	StartDirs [2]string
	// Settings are the loaded user settings.
	Settings config.Settings
	// SettingsPath is where the settings are saved.
	SettingsPath string
	// SettingsErr is set when the settings file was damaged; the user is told.
	SettingsErr error
	// Version is the program version shown in the About dialog.
	Version string
	// KnownHostsPath is the file with the trusted SSH host keys.
	KnownHostsPath string
	// Connections are the saved connections; it must not be nil.
	Connections *connections.Store
	// Hotlist is the list of favourite directories; nil means an empty list kept in memory.
	Hotlist *hotlist.Store
	// SecretsPath is the encrypted password file used when the system has no keyring.
	SecretsPath string
	// Secrets replaces the automatically chosen password store (used by tests).
	Secrets secrets.Store
	// addrs replaces the lookup of the computer's IP addresses (tests).
	addrs func() []lanAddr
	// StartupMessages are shown once at start, for example about damaged files.
	StartupMessages []string
	// ThemeColors are the colour overrides of theme.toml (key to colour).
	CustomDir string
}

// modalRef remembers an open dialog and the element that takes the keys.
type modalRef struct {
	name  string
	focus tview.Primitive
	// bounds is the area the dialog covers; nil means the area of focus.
	bounds tview.Primitive
}

// App is the main window with two panels.
type App struct {
	app    *tview.Application
	tr     *i18n.Translator
	pages  *tview.Pages
	panels [2]*Panel
	active int
	status *tview.TextView
	keyBar *tview.Flex
	modals []modalRef

	localAddrs    func() []lanAddr // reads the IP addresses; replaced in tests
	addrs         []lanAddr        // shown in the menu bar
	menuBar       *tview.TextView
	menuOpen      int  // index of the open drop-down, -1 when none
	menuSkipClick bool // swallow the click that follows a press which closed the menu

	panelRow *tview.Flex
	zoomed   bool // the active panel fills the whole width

	settings     config.Settings
	settingsPath string

	local      vfs.FS            // the local file system, for returning from a server
	restore    [2]restorePoint   // where each panel was before it connected
	archives   [2][]archiveFrame // archives a panel has entered, innermost last
	parked     [2]restorePoint   // an open connection of a panel that shows the local side meanwhile
	knownHosts string

	conns         *connections.Store
	hotlist       *hotlist.Store
	lastSearch    searchForm
	compareMethod compare.Method
	theme         Theme
	lastNetHost   string
	themeColors   map[string]string
	customDir     string
	cmdline       *tview.InputField
	cmdHistory    []string
	cmdHistPos    int
	secretsPath   string
	secretsMu     sync.Mutex
	secrets       secrets.Store // opened on first use
	version       string
}

// Run starts the user interface and blocks until the program is quit.
func Run(tr *i18n.Translator, fsys vfs.FS, opts Options) error {
	a := newApp(tr, fsys, opts)
	stop := make(chan struct{})
	defer close(stop)
	go a.watchAddrs(stop)
	if err := a.app.Run(); err != nil {
		return fmt.Errorf("run user interface: %w", err)
	}
	return nil
}

// newApp builds the whole window without starting the event loop.
func newApp(tr *i18n.Translator, fsys vfs.FS, opts Options) *App {
	a := &App{
		app:          tview.NewApplication(),
		tr:           tr,
		pages:        tview.NewPages(),
		settings:     opts.Settings,
		settingsPath: opts.SettingsPath,
		local:        fsys,
		knownHosts:   opts.KnownHostsPath,
		conns:        opts.Connections,
		hotlist:      opts.Hotlist,
		secretsPath:  opts.SecretsPath,
		secrets:      opts.Secrets,
		version:      opts.Version,
	}

	a.customDir = opts.CustomDir
	var themeProblems []string
	if p := a.customPath(themeFile); p != "" {
		colors, err := custom.LoadTheme(p)
		if err != nil {
			themeProblems = append(themeProblems, err.Error())
		}
		a.themeColors = colors
	}
	var more []string
	a.theme, more = themeFor(a.settings.Theme, a.themeColors)
	themeProblems = append(themeProblems, more...)
	setDialogColors(a.theme)
	if len(themeProblems) > 0 {
		opts.StartupMessages = append(opts.StartupMessages, a.tr.T("theme.problems", strings.Join(themeProblems, "\n")))
	}

	if a.hotlist == nil {
		a.hotlist, _ = hotlist.Load("")
	}
	a.panelRow = tview.NewFlex()
	for i := range a.panels {
		i := i
		p := newPanel(fsys, tr)
		p.onChange = a.updateStatus
		p.onPattern = a.askPattern
		p.onError = a.showError
		p.onFocus = func() { a.setActive(i) }
		p.onOpenFile = func(e vfs.Entry) { a.openFile(i, e) }
		p.onLeaveRoot = func() { a.leaveArchive(i) }
		p.queue = func(f func()) { a.app.QueueUpdateDraw(f) }
		p.SetDefaultSort(sortKeyFromName(a.settings.SortKey), a.settings.SortReverse)
		a.panels[i] = p
	}
	a.layoutPanels()

	a.status = tview.NewTextView().SetDynamicColors(false)
	a.status.SetBackgroundColor(a.theme.StatusBG)
	a.status.SetTextColor(a.theme.StatusFG)

	a.keyBar = tview.NewFlex()
	a.fillKeyBar()

	a.localAddrs = systemAddrs
	if opts.addrs != nil {
		a.localAddrs = opts.addrs
	}
	a.addrs = a.localAddrs()
	a.menuOpen = -1
	a.menuBar = a.newMenuBar()
	a.renderMenuBar()

	a.cmdline = a.newCmdline()
	root := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(a.menuBar, 1, 0, false).
		AddItem(a.panelRow, 0, 1, true).
		AddItem(a.cmdline, 1, 0, false).
		AddItem(a.status, 1, 0, false).
		AddItem(a.keyBar, 1, 0, false)
	a.pages.AddPage(mainPage, root, true, true)

	a.app.SetInputCapture(a.handleKey)
	a.app.SetMouseCapture(a.filterMouse)
	a.app.EnableMouse(a.settings.Mouse)
	a.app.SetRoot(a.pages, true)
	a.app.SetFocus(a.panels[0].table)
	for _, p := range a.panels {
		p.SetTheme(a.theme)
	}

	var startErr error
	for i, p := range a.panels {
		if err := p.SetPath(opts.StartDirs[i], ""); err != nil {
			startErr = err
		}
	}
	for _, msg := range opts.StartupMessages {
		a.showMessage("startup", a.tr.T("error.title"), msg)
	}
	if opts.SettingsErr != nil {
		a.showMessage("settingserror", a.tr.T("error.title"), a.tr.T("settings.loaderror", opts.SettingsErr.Error()))
	}
	if startErr != nil {
		a.showError(startErr)
	}
	a.updateStatus()
	return a
}

func sortKeyFromName(name string) vfs.SortKey {
	switch name {
	case "ext":
		return vfs.SortExt
	case "size":
		return vfs.SortSize
	case "time":
		return vfs.SortTime
	}
	return vfs.SortName
}

// barCell builds one clickable cell of a function key bar. The cell is as
// wide as its text, so that long labels still fit in narrow terminals. It
// reacts to a click only while enabled returns true.
func (a *App) barCell(num, label string, enabled func() bool, action func()) (*tview.TextView, int) {
	cell := tview.NewTextView().SetDynamicColors(true)
	cell.SetBackgroundColor(a.theme.BarBG)
	fmt.Fprintf(cell, "%s%s%s%s", colorTag(a.theme.BarKeyFG, a.theme.BarKeyBG), num, colorTag(a.theme.BarFG, a.theme.BarBG), label)
	cell.SetMouseCapture(func(mouse tview.MouseAction, ev *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		// tview calls this filter for every mouse event, wherever it
		// happened, so the position must be checked here.
		if ev == nil || !cell.InRect(ev.Position()) {
			return mouse, ev
		}
		switch mouse {
		case tview.MouseLeftDown, tview.MouseLeftUp:
			// Swallowed so that the bar never takes the keyboard focus.
			return mouse, nil
		case tview.MouseLeftClick, tview.MouseLeftDoubleClick:
			// tview reports a second click within the double-click
			// interval as a double click, even on another cell.
			if enabled() {
				action()
			}
			return mouse, nil
		}
		return mouse, ev
	})
	return cell, utf8.RuneCountInString(num) + utf8.RuneCountInString(label)
}

// fillKeyBar (re)builds the function key bar of the main window.
func (a *App) fillKeyBar() {
	a.keyBar.Clear()
	for i := 1; i <= 12; i++ {
		n := i
		cell, width := a.barCell(fmt.Sprint(n), a.tr.T(fmt.Sprintf("fkey.%d", n)),
			func() bool { return len(a.modals) == 0 },
			func() { a.runFKey(n, false) })
		a.keyBar.AddItem(cell, 0, width, false)
	}
}

// filterMouse keeps clicks away from the panels while a dialog is open.
func (a *App) filterMouse(ev *tcell.EventMouse, action tview.MouseAction) (*tcell.EventMouse, tview.MouseAction) {
	n := len(a.modals)
	if n == 0 || ev == nil {
		return ev, action
	}
	if a.modals[n-1].name == menuModal {
		// The menu bar stays usable while a drop-down is open.
		if x, y := ev.Position(); y == a.barRow() {
			// Reacting on the press is enough: dropping the event also
			// stops tview from turning the release into a click, which
			// would reach the bar once the drop-down is gone.
			if action == tview.MouseLeftDown {
				a.menuClick(x)
			}
			return nil, action
		}
	}
	top := a.modals[n-1].focus
	bounds := a.modals[n-1].bounds
	if bounds == nil {
		bounds = top
	}
	// A modal dialog swallows all clicks itself; other dialogs only own
	// the area they cover.
	if _, isModal := top.(*tview.Modal); !isModal {
		x, y := ev.Position()
		rx, ry, rw, rh := bounds.GetRect()
		if x < rx || x >= rx+rw || y < ry || y >= ry+rh {
			return nil, action
		}
	}
	return ev, action
}

func (a *App) handleKey(ev *tcell.EventKey) *tcell.EventKey {
	if len(a.modals) > 0 {
		return ev
	}
	if a.cmdlineFocused() {
		switch ev.Key() {
		case tcell.KeyEscape:
			a.leaveCmdline()
			return nil
		case tcell.KeyDelete:
			return ev // deletes a character in the line, not files
		}
	}
	switch k := ev.Key(); {
	case k == tcell.KeyTab:
		a.switchPanel()
		return nil
	case a.altCommand(ev) != nil:
		a.altCommand(ev)()
		return nil
	case a.menuByAlt(ev) >= 0:
		a.openMenu(a.menuByAlt(ev))
		return nil
	case k == tcell.KeyEscape && a.panels[a.active].search == "":
		// Esc first clears a quick search (the panel does that); without one it quits.
		a.confirmQuit()
		return nil
	case k == tcell.KeyCtrlZ:
		a.toggleZoom()
		return nil
	case k == tcell.KeyCtrlK:
		a.compareDirs()
		return nil
	case k == tcell.KeyCtrlX:
		a.focusCmdline()
		return nil
	case k == tcell.KeyCtrlO:
		a.openShell()
		return nil
	case k == tcell.KeyCtrlF:
		a.askSearch()
		return nil
	case k == tcell.KeyCtrlU:
		a.showUserMenu()
		return nil
	case k == tcell.KeyCtrlD:
		a.showHotlist()
		return nil
	case k == tcell.KeyCtrlE:
		// Always the internal editor, whatever the external editor setting.
		a.editInternal()
		return nil
	case k >= tcell.KeyF1 && k <= tcell.KeyF12:
		// Most terminals report Shift+F6 as F6 with a modifier.
		a.runFKey(int(k-tcell.KeyF1)+1, ev.Modifiers()&tcell.ModShift != 0)
		return nil
	case k == tcell.KeyF18:
		// xterm-style terminals report Shift+F6 as F18.
		a.runFKey(6, true)
		return nil
	case k == tcell.KeyDelete:
		a.runFKey(8, false)
		return nil
	}
	return ev
}

// runFKey runs the function behind F<n>; keys and mouse clicks share it.
func (a *App) runFKey(n int, shift bool) {
	switch n {
	case 1:
		a.showHelp()
	case 2:
		a.showConnect()
	case 3:
		a.viewCurrent()
	case 4:
		a.editCurrent()
	case 5:
		a.askTransfer(false, false)
	case 6:
		a.askTransfer(true, shift)
	case 7:
		a.askMkdir()
	case 8:
		a.confirmDelete()
	case 9:
		a.openMenu(0)
	case 10:
		a.confirmQuit()
	case 11:
		a.toggleZoom()
	case 12:
		a.showSettings()
	}
}

// barRow is the screen row of the menu bar.
func (a *App) barRow() int {
	_, y, _, _ := a.menuBar.GetRect()
	return y
}

// toggleZoom switches the active panel between full width and half width.
func (a *App) toggleZoom() {
	a.zoomed = !a.zoomed
	a.layoutPanels()
}

func (a *App) switchPanel() {
	a.active = 1 - a.active
	a.layoutPanels()
	a.updateStatus()
}

// setActive records which panel has the focus, for example after a click.
func (a *App) setActive(i int) {
	if a.active == i {
		return
	}
	a.active = i
	a.updateStatus()
}

// layoutPanels shows both panels, or only the active one while zoomed, and
// gives the key focus to the active panel.
func (a *App) layoutPanels() {
	a.panelRow.Clear()
	for i, p := range a.panels {
		if a.zoomed && i != a.active {
			continue
		}
		a.panelRow.AddItem(p.table, 0, 1, i == a.active)
	}
	a.app.SetFocus(a.panels[a.active].table)
}

func (a *App) updateStatus() {
	if a.status == nil {
		return
	}
	a.status.SetText(a.panels[a.active].StatusText())
	if a.cmdline != nil {
		a.cmdline.SetLabel(a.cmdlineLabel())
	}
}

// showModal displays p on top of the current pages. focus takes the keys.
func (a *App) showModal(name string, p tview.Primitive, focus tview.Primitive) {
	a.modals = append(a.modals, modalRef{name: name, focus: focus, bounds: focus})
	a.pages.AddPage(name, p, true, true)
	a.app.SetFocus(focus)
}

// closeModal removes a dialog. Closing a dialog that is not open does nothing.
func (a *App) closeModal(name string) {
	a.pages.RemovePage(name)
	for i, m := range a.modals {
		if m.name == name {
			a.modals = append(a.modals[:i], a.modals[i+1:]...)
			break
		}
	}
	if n := len(a.modals); n > 0 {
		a.app.SetFocus(a.modals[n-1].focus)
		return
	}
	a.app.SetFocus(a.panels[a.active].table)
	a.updateStatus()
}

func centered(p tview.Primitive, width, height int) tview.Primitive {
	column := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(nil, 0, 1, false).
		AddItem(p, height, 1, true).
		AddItem(nil, 0, 1, false)
	return tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(column, width, 1, true).
		AddItem(nil, 0, 1, false)
}

func (a *App) showMessage(name, title, text string) {
	modal := tview.NewModal().SetText(text).AddButtons([]string{a.tr.T("button.ok")})
	modal.SetTitle(" " + title + " ").SetBorder(true)
	modal.SetDoneFunc(func(int, string) { a.closeModal(name) })
	a.showModal(name, modal, modal)
}

// showError reports a failure to read a directory.
func (a *App) showError(err error) {
	a.showMessage("error", a.tr.T("error.title"), a.tr.T("error.list", err.Error()))
}

// showOpError reports a failed file operation.
func (a *App) showOpError(err error) {
	a.showMessage("error", a.tr.T("error.title"), a.tr.T("op.error", err.Error()))
}

func (a *App) notYet(stage int) {
	a.showMessage("notyet", a.tr.T("app.title"), a.tr.T("notyet", stage))
}

// prompt asks for one line of text.
func (a *App) prompt(name, title, label, initial string, ok func(string)) {
	const width = 72
	form := tview.NewForm()
	fieldWidth := width - 8 - utf8.RuneCountInString(label)
	form.AddInputField(label, initial, fieldWidth, nil, nil)
	apply := func() {
		value := form.GetFormItem(0).(*tview.InputField).GetText()
		a.closeModal(name)
		ok(value)
	}
	form.AddButton(a.tr.T("button.ok"), apply)
	form.AddButton(a.tr.T("button.cancel"), func() { a.closeModal(name) })
	form.SetCancelFunc(func() { a.closeModal(name) })
	// Enter in the text field confirms at once instead of moving to a button.
	form.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyEnter {
			if item, _ := form.GetFocusedItemIndex(); item >= 0 {
				apply()
				return nil
			}
		}
		return ev
	})
	form.SetBorder(true).SetTitle(" " + title + " ")
	a.showModal(name, centered(form, width, 9), form)
}

func (a *App) showHelp() {
	view := tview.NewTextView()
	view.SetBorder(true).SetTitle(" " + a.tr.T("help.title") + " ")
	view.SetText(strings.ReplaceAll(a.tr.T("help.text"), "\t", "   ") + "\n\n" + a.tr.T("help.community", CommunityURL))
	view.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyEnter || ev.Key() == tcell.KeyEscape || ev.Key() == tcell.KeyF1 {
			a.closeModal("help")
			return nil
		}
		return ev
	})
	a.showModal("help", centered(view, 76, 35), view)
}

func (a *App) confirmQuit() {
	modal := tview.NewModal().
		SetText(a.tr.T("quit.confirm")).
		AddButtons([]string{a.tr.T("button.yes"), a.tr.T("button.no")})
	modal.SetDoneFunc(func(index int, _ string) {
		if index == 0 {
			a.closeAll()
			a.app.Stop()
			return
		}
		a.closeModal("quit")
	})
	a.showModal("quit", modal, modal)
}

func (a *App) showSortMenu() {
	panel := a.panels[a.active]
	list := tview.NewList().ShowSecondaryText(false)
	list.SetBorder(true).SetTitle(" " + a.tr.T("sort.title") + " ")
	items := []struct {
		key  vfs.SortKey
		text string
	}{
		{vfs.SortName, "sort.name"},
		{vfs.SortExt, "sort.ext"},
		{vfs.SortSize, "sort.size"},
		{vfs.SortTime, "sort.time"},
	}
	for i, it := range items {
		it := it
		shortcut := rune('1' + i)
		list.AddItem(a.tr.T(it.text), "", shortcut, func() {
			a.closeModal("sort")
			panel.SetSort(it.key)
		})
	}
	list.SetCurrentItem(int(panel.sortKey))
	list.SetDoneFunc(func() { a.closeModal("sort") })
	a.showModal("sort", centered(list, 34, len(items)+2), list)
}

// askPattern asks for a pattern and marks (add) or unmarks matching files.
func (a *App) askPattern(add bool) {
	title := a.tr.T("mark.unselect.title")
	if add {
		title = a.tr.T("mark.select.title")
	}
	panel := a.panels[a.active]
	a.prompt("pattern", title, a.tr.T("mark.prompt"), "*", func(pattern string) {
		if err := panel.MarkPattern(pattern, add); err != nil {
			a.showMessage("error", a.tr.T("error.title"), a.tr.T("mark.error", pattern))
		}
	})
}

// getenv is replaced in tests.
var getenv = os.Getenv
