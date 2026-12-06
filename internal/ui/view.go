package ui

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/vfs"
)

const (
	viewLimit    = 1 << 20   // text shown at most
	viewHexLimit = 512 << 10 // bytes shown as hex dump
	binaryProbe  = 8000
)

// readHead reads at most limit bytes of a file and reports whether the file
// is longer.
func readHead(fsys vfs.FS, path string, limit int) ([]byte, bool, error) {
	in, err := fsys.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, int64(limit)+1))
	if err != nil {
		return nil, false, fmt.Errorf("read %q: %w", path, err)
	}
	if len(data) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

// viewEncoding is the character set the viewer reads text in.
type viewEncoding int

const (
	encUTF8 viewEncoding = iota
	encLatin1
)

// hasNUL reports whether the start of data holds a zero byte, which marks
// binary content.
func hasNUL(data []byte) bool {
	probe := data
	if len(probe) > binaryProbe {
		probe = probe[:binaryProbe]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

// trimCut drops the bytes of a character that a cut split at the end. Data
// that is invalid for another reason is returned unchanged.
func trimCut(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	// Look for a lead byte in the last three bytes that is followed only by
	// continuation bytes and is missing some of them.
	for i := 1; i < utf8.UTFMax && i <= len(data); i++ {
		b := data[len(data)-i]
		if b&0xC0 == 0x80 {
			continue // a continuation byte, look further back
		}
		need := 0
		switch {
		case b&0xE0 == 0xC0:
			need = 2
		case b&0xF0 == 0xE0:
			need = 3
		case b&0xF8 == 0xF0:
			need = 4
		}
		if need > i {
			return data[:len(data)-i]
		}
		break
	}
	return data
}

// decodeText turns file content into display text in the given character set.
// Line ends are normalised to "\n".
func decodeText(data []byte, enc viewEncoding) string {
	var text string
	if enc == encLatin1 {
		runes := make([]rune, len(data))
		for i, b := range data {
			runes[i] = rune(b)
		}
		text = string(runes)
	} else {
		text = strings.ToValidUTF8(string(trimCut(data)), "\uFFFD")
	}
	return strings.ReplaceAll(text, "\r\n", "\n")
}

// viewText prepares file content for display. Binary data becomes a hex dump.
// Text that is not valid UTF-8 is read as Latin-1 instead of being refused.
func viewText(data []byte) (text string, binary bool) {
	if hasNUL(data) {
		return hexView(data), true
	}
	if utf8.Valid(trimCut(data)) {
		return decodeText(data, encUTF8), false
	}
	return decodeText(data, encLatin1), false
}

func hexView(data []byte) string {
	if len(data) > viewHexLimit {
		data = data[:viewHexLimit]
	}
	return hex.Dump(data)
}

// viewer is the state of one open file viewer.
type viewer struct {
	a         *App
	name      string
	data      []byte
	truncated bool

	hex  bool
	wrap bool
	enc  viewEncoding

	query   string
	display string   // the text on screen, before tags are added
	matches [][2]int // byte ranges of the query in display
	current int

	view *tview.TextView
}

const maxViewMatches = 2000

// viewCurrent shows the file under the cursor (F3).
func (a *App) viewCurrent() {
	panel := a.panels[a.active]
	e := panel.Current()
	if e == nil || e.IsDir {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("view.notfile"))
		return
	}
	if line, ok := a.viewerCommand(panel, *e); ok {
		a.afterCommand(runInTerminal(a, panel.Path(), []string{"sh", "-c", line}, false))
		return
	}
	a.viewFile(panel.FS(), panel.FS().Join(panel.Path(), e.Name), e.Name)
}

// viewFile shows a file in the viewer; reading runs in the background.
func (a *App) viewFile(fsys vfs.FS, path, name string) {
	go func() {
		data, truncated, err := readHead(fsys, path, viewLimit)
		a.app.QueueUpdateDraw(func() {
			if err != nil {
				a.showMessage("error", a.tr.T("error.title"), a.tr.T("view.error", err.Error()))
				return
			}
			a.showViewer(name, data, truncated)
		})
	}()
}

// showViewer opens the viewer on in-memory content.
func (a *App) showViewer(name string, data []byte, truncated bool) {
	v := &viewer{a: a, name: name, data: data, truncated: truncated}
	v.hex = hasNUL(data)
	if !v.hex && !utf8.Valid(trimCut(data)) {
		v.enc = encLatin1
	}
	v.view = tview.NewTextView().SetWrap(false).SetDynamicColors(true).SetRegions(true)
	v.view.SetBorder(true)
	hint := tview.NewTextView().SetText(a.tr.T("view.hint"))
	hint.SetBackgroundColor(a.theme.BarBG)
	hint.SetTextColor(a.theme.BarFG)
	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(v.view, 0, 1, true).
		AddItem(hint, 1, 0, false)
	v.view.SetInputCapture(v.handleKey)
	v.render()
	a.showModal("view", box, v.view)
	a.modals[len(a.modals)-1].bounds = box
}

func (v *viewer) title() string {
	t := v.a.tr.T("view.title", v.name)
	if v.hex {
		t += " " + v.a.tr.T("view.hexmode")
	} else if v.enc == encLatin1 {
		t += " " + v.a.tr.T("view.latin1")
	}
	if v.truncated {
		t += " " + v.a.tr.T("view.truncated", humanSize(viewLimit))
	}
	if v.query != "" {
		if len(v.matches) == 0 {
			t += " " + v.a.tr.T("view.notfound")
		} else {
			t += " " + v.a.tr.T("view.found", v.current+1, len(v.matches))
		}
	}
	return t
}

// render rebuilds the text on screen: the content in the current mode, with
// the matches of the search marked.
func (v *viewer) render() {
	if v.hex {
		v.display = hexView(v.data)
	} else {
		v.display = decodeText(v.data, v.enc)
	}
	v.findAll()
	var b strings.Builder
	pos := 0
	for i, m := range v.matches {
		b.WriteString(tview.Escape(v.display[pos:m[0]]))
		fmt.Fprintf(&b, `["m%d"]%s[""]`, i, tview.Escape(v.display[m[0]:m[1]]))
		pos = m[1]
	}
	b.WriteString(tview.Escape(v.display[pos:]))
	v.view.SetWrap(v.wrap).SetWordWrap(v.wrap)
	v.view.SetText(b.String())
	v.view.SetTitle(" " + v.title() + " ")
	v.showCurrent()
}

// findAll collects the matches of the query, ignoring case.
func (v *viewer) findAll() {
	v.matches = nil
	if v.query == "" {
		return
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(v.query))
	if err != nil {
		return
	}
	for _, m := range re.FindAllStringIndex(v.display, maxViewMatches) {
		v.matches = append(v.matches, [2]int{m[0], m[1]})
	}
	if v.current >= len(v.matches) {
		v.current = 0
	}
}

// showCurrent highlights the current match and scrolls to it.
func (v *viewer) showCurrent() {
	if len(v.matches) == 0 {
		v.view.Highlight()
		return
	}
	v.view.Highlight(fmt.Sprintf("m%d", v.current))
	v.view.ScrollToHighlight()
}

// step moves to the next (dir 1) or previous (dir -1) match.
func (v *viewer) step(dir int) {
	if len(v.matches) == 0 {
		return
	}
	v.current = (v.current + dir + len(v.matches)) % len(v.matches)
	v.view.SetTitle(" " + v.title() + " ")
	v.showCurrent()
}

func (v *viewer) askSearch() {
	v.a.prompt("viewsearch", v.a.tr.T("view.search.title"), v.a.tr.T("view.search.label"), v.query, func(q string) {
		v.query, v.current = q, 0
		v.render()
	})
}

func (v *viewer) handleKey(ev *tcell.EventKey) *tcell.EventKey {
	switch ev.Key() {
	case tcell.KeyEscape, tcell.KeyF3, tcell.KeyF10:
		v.a.closeModal("view")
		return nil
	case tcell.KeyF2:
		v.wrap = !v.wrap
		v.render()
		return nil
	case tcell.KeyF4:
		v.hex = !v.hex
		v.render()
		return nil
	case tcell.KeyF7:
		v.askSearch()
		return nil
	case tcell.KeyF8:
		if !v.hex {
			v.enc = 1 - v.enc
			v.render()
		}
		return nil
	case tcell.KeyRune:
		switch ev.Rune() {
		case 'q', 'Q':
			v.a.closeModal("view")
			return nil
		case '/':
			v.askSearch()
			return nil
		case 'n':
			v.step(1)
			return nil
		case 'N':
			v.step(-1)
			return nil
		}
	}
	return ev
}
