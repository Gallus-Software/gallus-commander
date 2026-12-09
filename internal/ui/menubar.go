package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

const menuModal = "menu"

// menuItem is one entry of a drop-down menu; key is the shortcut shown on the
// right and may be empty.
type menuItem struct {
	label, key string
	action     func()
}

// menuDef is one title of the menu bar with its entries.
type menuDef struct {
	title string
	items []menuItem
}

// menus describes the menu bar. It is built on demand so that it always
// follows the current language.
func (a *App) menus() []menuDef {
	t := a.tr.T
	fkey := func(n int) func() { return func() { a.runFKey(n, false) } }
	defs := []menuDef{
		{t("menu.file"), []menuItem{
			{t("menu.item.view"), "F3", fkey(3)},
			{t("menu.item.edit"), "F4", fkey(4)},
			{t("menu.item.copy"), "F5", fkey(5)},
			{t("menu.item.move"), "F6", fkey(6)},
			{t("menu.item.mkdir"), "F7", fkey(7)},
			{t("menu.item.delete"), "F8", fkey(8)},
			{t("menu.item.attrs"), "Alt+R", a.askAttrs},
			{t("menu.item.pack"), "Alt+K", a.askPack},
			{t("menu.item.unpack"), "Alt+X", a.askUnpack},
			{t("menu.item.quit"), "F10", fkey(10)},
		}},
		{t("menu.panel"), []menuItem{
			{t("menu.item.sort"), "", a.showSortMenu},
			{t("menu.item.select"), "+", func() { a.askPattern(true) }},
			{t("menu.item.unselect"), "-", func() { a.askPattern(false) }},
			{t("menu.item.switch"), "Tab", a.switchPanel},
			{t("menu.item.zoom"), "F11", fkey(11)},
			{t("menu.item.hotlist"), "Ctrl+D", a.showHotlist},
		}},
		{t("menu.connection"), []menuItem{
			{t("menu.item.connect"), "F2", fkey(2)},
			{t("menu.item.local"), "Alt+L", func() { a.toggleLocal(a.active) }},
		}},
		{t("menu.tools"), []menuItem{
			{t("menu.item.search"), "Ctrl+F", a.askSearch},
			{t("menu.item.compare"), "Ctrl+K", a.compareDirs},
			{t("menu.item.command"), "Ctrl+X", a.focusCmdline},
			{t("menu.item.shell"), "Ctrl+O", a.openShell},
			{t("menu.item.usermenu"), "Ctrl+U", a.showUserMenu},
			{t("menu.item.lookup"), "", func() { a.askNetTool(toolLookup) }},
			{t("menu.item.ping"), "", func() { a.askNetTool(toolPing) }},
			{t("menu.item.trace"), "", func() { a.askNetTool(toolTrace) }},
		}},
		{t("menu.settings"), []menuItem{
			{t("menu.item.settings"), "F12", fkey(12)},
			{t("menu.item.edit.menu"), "", func() { a.editCustomFile(userMenuFile, sampleMenu) }},
			{t("menu.item.edit.types"), "", func() { a.editCustomFile(fileTypesFile, sampleFileTypes) }},
			{t("menu.item.edit.colors"), "", func() { a.editCustomFile(themeFile, themeSample()) }},
		}},
		{t("menu.help"), []menuItem{
			{t("menu.item.help"), "F1", fkey(1)},
			{t("menu.item.community"), "", a.showCommunity},
		}},
	}
	if len(a.addrs) > 0 {
		defs = append(defs, a.addrMenu())
	}
	// About stays last: the bar puts it at the right edge.
	return append(defs, menuDef{t("menu.about"), []menuItem{
		{t("menu.item.about"), "", a.showAbout},
	}})
}

// isAddrMenu reports whether menu i of defs is the IP address entry, which
// sits just before About and has no underlined initial and no Alt shortcut.
func (a *App) isAddrMenu(defs []menuDef, i int) bool {
	return len(a.addrs) > 0 && i == len(defs)-2
}

// addrMenu is the entry that shows the IP addresses of this computer: the
// first one as its title, and a drop-down with all of them when there are
// several.
func (a *App) addrMenu() menuDef {
	title := a.addrs[0].IP
	if len(a.addrs) > 1 {
		title += " ▼"
	}
	items := make([]menuItem, len(a.addrs))
	for i, ad := range a.addrs {
		items[i] = menuItem{label: ad.IP, key: ad.Iface, action: func() {}}
	}
	return menuDef{title: title, items: items}
}

// menuSpan returns the first column and the width of every title in the bar.
func menuSpans(defs []menuDef, width int) [][2]int {
	spans := make([][2]int, len(defs))
	x := 0
	for i, d := range defs {
		w := utf8.RuneCountInString(d.title) + 2
		spans[i] = [2]int{x, w}
		x += w
	}
	// The last title (About) sits at the right edge when there is room.
	if n := len(spans); n > 1 && width > 0 {
		if right := width - spans[n-1][1]; right > spans[n-2][0]+spans[n-2][1] {
			spans[n-1][0] = right
		}
	}
	return spans
}

// newMenuBar builds the one-line menu bar at the top of the window.
func (a *App) newMenuBar() *tview.TextView {
	bar := tview.NewTextView().SetDynamicColors(true)
	bar.SetBackgroundColor(a.theme.MenuBG)
	// The About title is right-aligned, so the bar is drawn again when its
	// width becomes known or changes.
	lastWidth := 0
	bar.SetDrawFunc(func(_ tcell.Screen, x, y, w, h int) (int, int, int, int) {
		if w != lastWidth {
			lastWidth = w
			go a.app.QueueUpdateDraw(a.renderMenuBar)
		}
		return x, y, w, h
	})
	bar.SetMouseCapture(func(mouse tview.MouseAction, ev *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		// tview calls this filter wherever the mouse is, so check the position.
		if ev == nil || !bar.InRect(ev.Position()) {
			return mouse, ev
		}
		switch mouse {
		case tview.MouseLeftDown:
			// A press that closed the drop-down is followed by a click
			// once the button is released; that click must not reopen it.
			if len(a.modals) == 0 {
				a.menuSkipClick = false
			}
			return mouse, nil
		case tview.MouseLeftUp:
			return mouse, nil
		case tview.MouseLeftClick, tview.MouseLeftDoubleClick:
			if skip := a.menuSkipClick; skip {
				a.menuSkipClick = false
			} else if len(a.modals) == 0 {
				x, _ := ev.Position()
				if i := a.menuAt(x); i >= 0 {
					a.openMenu(i)
				}
			}
			return mouse, nil
		}
		return mouse, ev
	})
	return bar
}

// menuAt returns the title at screen column x, or -1.
func (a *App) menuAt(x int) int {
	barX, _, _, _ := a.menuBar.GetRect()
	x -= barX
	for i, s := range menuSpans(a.menus(), a.barWidth()) {
		if x >= s[0] && x < s[0]+s[1] {
			return i
		}
	}
	return -1
}

// renderMenuBar draws the titles; the open one is highlighted.
func (a *App) renderMenuBar() {
	var b strings.Builder
	defs := a.menus()
	col := 0
	for i, s := range menuSpans(defs, a.barWidth()) {
		b.WriteString(strings.Repeat(" ", s[0]-col))
		title := defs[i].title
		if !a.isAddrMenu(defs, i) { // the address has no shortcut letter
			first, size := utf8.DecodeRuneInString(title)
			title = "[::u]" + string(first) + "[::-]" + title[size:]
		}
		if i == a.menuOpen {
			fmt.Fprintf(&b, "%s %s %s", colorTag(a.theme.MenuSelFG, a.theme.MenuSelBG), title, colorTag(a.theme.MenuFG, a.theme.MenuBG))
		} else {
			fmt.Fprintf(&b, "%s %s ", colorTag(a.theme.MenuFG, a.theme.MenuBG), title)
		}
		col = s[0] + s[1]
	}
	a.menuBar.SetText(b.String())
}

// openMenu opens drop-down i (wrapping around) below its title, replacing a
// drop-down that is open already.
func (a *App) openMenu(i int) {
	if len(a.modals) == 0 {
		a.refreshAddrs() // the network may have changed since the last look
	}
	defs := a.menus()
	i = (i%len(defs) + len(defs)) % len(defs)
	if n := len(a.modals); n > 0 {
		if a.modals[n-1].name != menuModal {
			return
		}
		a.closeModal(menuModal)
	}
	a.menuOpen = i
	a.renderMenuBar()

	def := defs[i]
	labelW, keyW := 0, 0
	for _, it := range def.items {
		labelW = max(labelW, utf8.RuneCountInString(it.label))
		keyW = max(keyW, utf8.RuneCountInString(it.key))
	}
	list := tview.NewList().ShowSecondaryText(false)
	list.SetBorder(true)
	list.SetBackgroundColor(a.theme.MenuBG)
	// Colours are set with both foreground and background: a style without a
	// background would show the terminal's own background (black in PuTTY).
	list.SetMainTextStyle(tcell.StyleDefault.Foreground(a.theme.MenuFG).Background(a.theme.MenuBG))
	list.SetSelectedStyle(tcell.StyleDefault.Foreground(a.theme.MenuSelFG).Background(a.theme.MenuSelBG))
	for _, it := range def.items {
		it := it
		text := it.label + strings.Repeat(" ", labelW-utf8.RuneCountInString(it.label)+2) + it.key
		list.AddItem(text, "", 0, func() {
			a.closeMenu()
			it.action()
		})
	}
	list.SetDoneFunc(a.closeMenu)
	list.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if n := a.menuByAlt(ev); n >= 0 {
			a.openMenu(n)
			return nil
		}
		switch ev.Key() {
		case tcell.KeyLeft:
			a.openMenu(i - 1)
			return nil
		case tcell.KeyRight:
			a.openMenu(i + 1)
			return nil
		case tcell.KeyF9:
			a.closeMenu()
			return nil
		}
		return ev
	})

	width := labelW + keyW + 2 + 4
	if keyW == 0 {
		width = labelW + 4
	}
	_, _, screenW, _ := a.menuBar.GetRect()
	x := min(menuSpans(defs, screenW)[i][0], max(0, screenW-width))
	column := tview.NewFlex().
		AddItem(nil, x, 0, false).
		AddItem(list, width, 0, true).
		AddItem(nil, 0, 1, false)
	outer := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(nil, 1, 0, false).
		AddItem(column, a.menuHeight(len(def.items)), 0, true).
		AddItem(nil, 0, 1, false)
	a.showModal(menuModal, outer, list)
	// A click opens the menu from the mouse handler; make sure it gets drawn.
	go a.app.Draw()
}

// refreshAddrs reads the IP addresses again and redraws the bar when they
// changed.
func (a *App) refreshAddrs() {
	a.setAddrs(a.localAddrs())
}

func (a *App) setAddrs(next []lanAddr) {
	if slices.Equal(a.addrs, next) {
		return
	}
	a.addrs = next
	a.renderMenuBar()
}

// watchAddrs looks for changed addresses now and then until stop is closed.
// The interfaces are read outside the UI thread.
func (a *App) watchAddrs(stop <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			next := a.localAddrs()
			a.app.QueueUpdateDraw(func() {
				// A drop-down is open: the titles must not shift under it.
				if len(a.modals) == 0 {
					a.setAddrs(next)
				}
			})
		}
	}
}

// closeMenu closes the open drop-down.
func (a *App) closeMenu() {
	a.menuOpen = -1
	a.renderMenuBar()
	a.closeModal(menuModal)
	go a.app.Draw()
}

// menuClick handles a click on the menu bar while a drop-down is open: it
// switches to the clicked title, or closes the drop-down on the same one.
func (a *App) menuClick(x int) {
	a.menuSkipClick = true
	i := a.menuAt(x)
	switch {
	case i < 0:
		a.closeMenu()
	case i == a.menuOpen:
		a.closeMenu()
	default:
		a.openMenu(i)
	}
}

// barWidth is the width of the menu bar in columns; 0 before the first draw.
func (a *App) barWidth() int {
	_, _, w, _ := a.menuBar.GetRect()
	return w
}

// showAbout shows the program name, version and credits.
func (a *App) showAbout() {
	t := a.tr.T
	a.showWideMessage("about", t("about.title"), t("about.text", a.version)+"\n\n"+t("about.community", CommunityURL))
}

// menuHotkey is the letter that opens a menu together with Alt: the initial
// of its title, so that it follows the language.
func menuHotkey(title string) rune {
	r, _ := utf8.DecodeRuneInString(title)
	return foldRune(r)
}

// foldRune lowercases r and drops the umlaut, so that Alt+U also opens a menu
// titled "Über": terminals do not all send Alt together with a non-ASCII letter.
func foldRune(r rune) rune {
	r = unicode.ToLower(r)
	switch r {
	case 'ä':
		return 'a'
	case 'ö':
		return 'o'
	case 'ü':
		return 'u'
	}
	return r
}

// menuByAlt returns the menu that Alt+letter selects, or -1.
func (a *App) menuByAlt(ev *tcell.EventKey) int {
	if ev.Key() != tcell.KeyRune || ev.Modifiers()&tcell.ModAlt == 0 {
		return -1
	}
	r := foldRune(ev.Rune())
	defs := a.menus()
	for i, d := range defs {
		if !a.isAddrMenu(defs, i) && menuHotkey(d.title) == r {
			return i
		}
	}
	return -1
}

// menuHeight is the height of a drop-down with n entries. On a small terminal
// it is cut to what fits below the bar, and the list then scrolls.
func (a *App) menuHeight(n int) int {
	h := n + 2
	if _, _, _, total := a.pages.GetRect(); total > 0 {
		h = min(h, max(3, total-1))
	}
	return h
}
