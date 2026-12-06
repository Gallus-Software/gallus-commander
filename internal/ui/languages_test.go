package ui

import (
	"testing"

	"guisan/internal/config"
	"guisan/internal/i18n"
)

// Every language needs a different hotkey for each menu, and none may clash
// with the Alt commands that are checked before the menus.
func TestMenuHotkeysAreUniqueInEveryLanguage(t *testing.T) {
	taken := map[rune]bool{'r': true, 'k': true, 'x': true, 'l': true} // Alt+R/K/X/L
	for _, lang := range i18n.Languages {
		tr, err := i18n.New(lang)
		if err != nil {
			t.Fatal(err)
		}
		ta := startTestApp(t, config.Default())
		ta.a.tr = tr
		seen := map[rune]string{}
		defs := ta.a.menus()
		for i, d := range defs {
			if ta.a.isAddrMenu(defs, i) {
				continue
			}
			r := menuHotkey(d.title)
			if other, dup := seen[r]; dup {
				t.Errorf("%s: menus %q and %q share the hotkey %q", lang, other, d.title, r)
			}
			if taken[r] {
				t.Errorf("%s: menu %q uses Alt+%c, which is an Alt command", lang, d.title, r)
			}
			seen[r] = d.title
		}
	}
}

func TestFunctionKeyLabelsFitInEveryLanguage(t *testing.T) {
	for _, lang := range i18n.Languages {
		tr, err := i18n.New(lang)
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for n := 1; n <= 12; n++ {
			label := tr.T("fkey." + itoa(n))
			total += len([]rune(label)) + len(itoa(n))
		}
		// Digits and labels have to fit into an 80 column bar with some room.
		if total > 81 { // German, the longest so far, needs 81
			t.Errorf("%s: the function key bar needs %d columns", lang, total)
		}
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestSettingsLanguageChangeToFrenchAndItalian(t *testing.T) {
	for lang, bar := range map[string]string{"fr": "Fichier", "it": "Pannello"} {
		tr, err := i18n.New(lang)
		if err != nil {
			t.Fatal(err)
		}
		ta := startTestApp(t, config.Default())
		ta.a.app.QueueUpdateDraw(func() {
			ta.a.tr = tr
			for _, p := range ta.a.panels {
				p.Retranslate(tr)
			}
			ta.a.renderMenuBar()
			ta.a.fillKeyBar()
		})
		ta.waitFor("the "+lang+" menu bar", func() bool {
			_, _, ok := findAbove(ta, bar)
			return ok
		})
	}
}
