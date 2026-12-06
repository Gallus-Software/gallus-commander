package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
	"guisan/internal/i18n"
)

// TestDialogsFitSmallTerminal opens the main dialogs on an 80x24 terminal in
// both languages and checks that their buttons are visible.
func TestDialogsFitSmallTerminal(t *testing.T) {
	for _, lang := range []string{i18n.LangEN, i18n.LangDE} {
		t.Run(lang, func(t *testing.T) {
			ta := startTestApp(t, config.Default())
			tr, err := i18n.New(lang)
			if err != nil {
				t.Fatal(err)
			}
			ta.a.app.QueueUpdate(func() { ta.a.tr = tr })
			ta.sync()
			ta.screen.SetSize(80, 24)
			time.Sleep(100 * time.Millisecond)
			ta.sync()

			screenText := func() string {
				var b strings.Builder
				_, h := ta.screen.Size()
				for y := 0; y < h; y++ {
					b.WriteString(rowText(ta.screen, y) + "\n")
				}
				return b.String()
			}
			check := func(what string, keys []tcell.Key, want ...string) {
				for _, k := range keys {
					ta.key(k)
				}
				time.Sleep(100 * time.Millisecond)
				ta.sync()
				text := screenText()
				for _, w := range want {
					if !strings.Contains(text, tr.T(w)) {
						t.Errorf("%s: %q (%s) not visible on 80x24:\n%s", what, tr.T(w), w, text)
					}
				}
				for len(ta.modalNames()) > 0 {
					ta.key(tcell.KeyEscape)
				}
			}
			check("settings", []tcell.Key{tcell.KeyF12}, "button.save", "button.cancel")
			check("connections", []tcell.Key{tcell.KeyF2}, "connections.btn.connect", "connections.btn.new", "connections.btn.delete", "connections.btn.close")
			check("new connection", []tcell.Key{tcell.KeyF2, tcell.KeyInsert}, "connect.button", "button.save", "button.cancel")
		})
	}
}
