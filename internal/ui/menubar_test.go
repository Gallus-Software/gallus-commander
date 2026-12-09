package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
	"guisan/internal/i18n"
)

func TestMenuBarIsShownOnTheTopRow(t *testing.T) {
	ta := startTestApp(t, config.Default())
	for _, title := range []string{"File", "Panel", "Connection", "Settings", "Help"} {
		if _, _, ok := findTextOnRow(ta.screen, title, 0); !ok {
			t.Errorf("menu title %q missing on the top row:\n%s", title, dumpScreen(ta.screen))
		}
	}
}

func TestF9OpensMenuAndKeysNavigate(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF9)
	if !ta.hasModal(menuModal) {
		t.Fatalf("modals = %v, want the menu", ta.modalNames())
	}
	time.Sleep(50 * time.Millisecond)
	if _, _, ok := findAbove(ta, "Make directory"); !ok {
		t.Errorf("the File menu is not shown:\n%s", dumpScreen(ta.screen))
	}
	ta.key(tcell.KeyRight) // Panel
	if ta.a.menuOpen != 1 {
		t.Errorf("menuOpen = %d, want 1", ta.a.menuOpen)
	}
	ta.key(tcell.KeyLeft)
	ta.key(tcell.KeyLeft) // wraps to About
	if ta.a.menuOpen != 6 {
		t.Errorf("menuOpen = %d, want 6 (wrapped)", ta.a.menuOpen)
	}
	ta.key(tcell.KeyEscape)
	if len(ta.modalNames()) != 0 || ta.a.menuOpen != -1 {
		t.Errorf("modals = %v, menuOpen = %d, want the menu closed", ta.modalNames(), ta.a.menuOpen)
	}
}

func TestMenuItemRunsItsAction(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF9)
	ta.key(tcell.KeyRight) // Panel
	ta.key(tcell.KeyEnter) // Sort by …
	if !ta.hasModal("sort") || ta.hasModal(menuModal) {
		t.Errorf("modals = %v, want only the sort dialog", ta.modalNames())
	}
}

func TestMenuBarMouse(t *testing.T) {
	ta := startTestApp(t, config.Default())
	x, y, ok := findTextOnRow(ta.screen, "Panel", 0)
	if !ok {
		t.Fatal("Panel title not found")
	}
	ta.click(x+1, y)
	if !ta.hasModal(menuModal) || ta.a.menuOpen != 1 {
		t.Fatalf("modals = %v, menuOpen = %d, want the Panel menu", ta.modalNames(), ta.a.menuOpen)
	}
	// A second click on the same title closes it again.
	ta.click(x+1, y)
	if ta.hasModal(menuModal) {
		t.Errorf("modals = %v, want the menu closed", ta.modalNames())
	}
}

func TestAboutMenuIsRightAlignedAndShowsCredits(t *testing.T) {
	ta := startTestApp(t, config.Default())
	time.Sleep(100 * time.Millisecond)
	x, y, ok := findTextOnRow(ta.screen, "About", 0)
	if !ok {
		t.Fatalf("About title missing:\n%s", dumpScreen(ta.screen))
	}
	if w, _ := ta.screen.Size(); x < w-12 {
		t.Errorf("About starts at column %d, want it at the right edge (width %d)", x, w)
	}
	ta.click(x+1, y)
	ta.key(tcell.KeyEnter)
	if !ta.hasModal("about") {
		t.Fatalf("modals = %v, want the about dialog", ta.modalNames())
	}
	time.Sleep(50 * time.Millisecond)
	for _, s := range []string{"Gallus-Commander", "EUL.CH GmbH", "Reto Waldvogel", CommunityURL} {
		if _, _, ok := findAbove(ta, s); !ok {
			t.Errorf("%q missing in the about dialog:\n%s", s, dumpScreen(ta.screen))
		}
	}
}

func TestAltLetterOpensMenu(t *testing.T) {
	ta := startTestApp(t, config.Default())
	// The test app runs in English: Alt+P is the Panel menu.
	ta.screen.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	time.Sleep(50 * time.Millisecond)
	ta.sync()
	if !ta.hasModal(menuModal) || ta.a.menuOpen != 1 {
		t.Fatalf("modals = %v, menuOpen = %d, want the Panel menu", ta.modalNames(), ta.a.menuOpen)
	}
	// Alt+letter also switches while a menu is open.
	ta.screen.InjectKey(tcell.KeyRune, 'h', tcell.ModAlt)
	time.Sleep(50 * time.Millisecond)
	ta.sync()
	if ta.a.menuOpen != 5 {
		t.Errorf("menuOpen = %d, want 5 (Help)", ta.a.menuOpen)
	}
}

func TestEscQuitsOnlyWithoutQuickSearch(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyEscape)
	if !ta.hasModal("quit") {
		t.Fatalf("modals = %v, want the quit question", ta.modalNames())
	}
	ta.key(tcell.KeyEscape) // closes nothing by itself: the question is a modal with buttons
	ta.a.app.QueueUpdateDraw(func() { ta.a.closeModal("quit") })
	ta.sync()
	// A quick search is cleared first.
	ta.screen.InjectKey(tcell.KeyRune, 'z', tcell.ModNone)
	time.Sleep(50 * time.Millisecond)
	ta.key(tcell.KeyEscape)
	if ta.hasModal("quit") {
		t.Errorf("Esc must clear the quick search first, modals = %v", ta.modalNames())
	}
	ta.key(tcell.KeyEscape)
	if !ta.hasModal("quit") {
		t.Errorf("a second Esc should ask to quit, modals = %v", ta.modalNames())
	}
}

func TestFoldRuneAcceptsPlainLetterForUmlaut(t *testing.T) {
	for in, want := range map[rune]rune{'Ü': 'u', 'ü': 'u', 'Ä': 'a', 'Ö': 'o', 'P': 'p'} {
		if got := foldRune(in); got != want {
			t.Errorf("foldRune(%q) = %q, want %q", in, got, want)
		}
	}
	if menuHotkey("Über") != 'u' {
		t.Errorf("hotkey of Über = %q, want u", menuHotkey("Über"))
	}
}

func TestDropDownScrollsOnASmallTerminal(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.screen.SetSize(60, 9)
	time.Sleep(100 * time.Millisecond)
	ta.sync()
	ta.key(tcell.KeyF9)
	for i := 0; i < 9; i++ { // down to the last entry, Quit
		ta.key(tcell.KeyDown)
	}
	time.Sleep(100 * time.Millisecond)
	if _, _, ok := findAbove(ta, "Quit"); !ok {
		t.Errorf("the selected last entry is not visible on a small terminal:\n%s", dumpScreen(ta.screen))
	}
}

func TestDropDownColoursDoNotDependOnTheTerminalBackground(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF9)
	ta.key(tcell.KeyDown) // the second entry, Edit, is selected
	time.Sleep(100 * time.Millisecond)
	cells, w, _ := ta.screen.GetContents()
	styleAt := func(text string) tcell.Style {
		x, y, ok := findAbove(ta, text)
		if !ok {
			t.Fatalf("%q not found:\n%s", text, dumpScreen(ta.screen))
		}
		return cells[y*w+x].Style
	}
	for text, want := range map[string][2]tcell.Color{
		"View": {tcell.ColorBlack, tcell.ColorTeal},  // not selected
		"Edit": {tcell.ColorBlack, tcell.ColorWhite}, // selected
	} {
		fg, bg, _ := styleAt(text).Decompose()
		if fg != want[0] || bg != want[1] {
			t.Errorf("%s: foreground %v, background %v; want %v on %v", text, fg, bg, want[0], want[1])
		}
	}
}

func TestCommunityDialogShowsAddress(t *testing.T) {
	ta := startTestApp(t, config.Default())
	time.Sleep(100 * time.Millisecond)
	ta.a.app.QueueUpdateDraw(ta.a.showCommunity)
	time.Sleep(100 * time.Millisecond)
	ta.sync()
	if !ta.hasModal("about") {
		t.Fatalf("modals = %v, want the community dialog", ta.modalNames())
	}
	for _, s := range []string{"Discord", CommunityURL} {
		if _, _, ok := findAbove(ta, s); !ok {
			t.Errorf("%q missing in the community dialog:\n%s", s, dumpScreen(ta.screen))
		}
	}
}

func TestCommunityAddressIsInEveryLanguageAndTheHelp(t *testing.T) {
	for _, lang := range []string{"de", "en", "fr", "it"} {
		tr, err := i18n.New(lang)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"community.text", "about.community", "help.community"} {
			if got := tr.T(key, CommunityURL); !strings.Contains(got, CommunityURL) {
				t.Errorf("%s %s = %q, want the address in it", lang, key, got)
			}
		}
	}
}
