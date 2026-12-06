package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
	"guisan/internal/vfs"
)

func TestExpandMacros(t *testing.T) {
	c := macroContext{
		current: "my file.tar.gz", selected: []string{"a", "b c"},
		dir: "/home/u", otherDir: "/tmp/x y", otherCurrent: "o.txt",
	}
	cases := map[string]string{
		"cp %f %D":            "cp 'my file.tar.gz' '/tmp/x y'",
		"ls %d":               "ls '/home/u'",
		"tar cf %b.tar %s":    "tar cf 'my file.tar'.tar 'a' 'b c'",
		"echo %e":             "echo 'gz'",
		"diff %f %F":          "diff 'my file.tar.gz' 'o.txt'",
		"100%% %z":            "100% %z",
		"echo %F %D %d %e %b": "echo 'o.txt' '/tmp/x y' '/home/u' 'gz' 'my file.tar'",
	}
	for in, want := range cases {
		if got := expandMacros(in, c); got != want {
			t.Errorf("expandMacros(%q) = %q, want %q", in, got, want)
		}
	}
	if got := expandMacros("a %f b %F", macroContext{}); got != "a  b " {
		t.Errorf("macros without a value = %q", got)
	}
}

func customApp(t *testing.T) (*testApp, string) {
	t.Helper()
	dir := t.TempDir()
	ta := startTestAppOpts(t, config.Default(), func(o *Options) { o.CustomDir = dir })
	return ta, dir
}

func TestUserMenuRunsTheEntry(t *testing.T) {
	ran := recordCommands(t)
	ta, dir := customApp(t)
	menu := "[[entry]]\nkey = \"x\"\ntitle = \"Show it\"\ncommand = \"echo %f\"\n"
	if err := os.WriteFile(filepath.Join(dir, "menu.toml"), []byte(menu), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ta.dir, "zz.txt"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ta.a.panels[0].Reload(); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	moveTo(t, ta, "zz.txt")
	ta.key(tcell.KeyCtrlU)
	if !ta.hasModal("usermenu") {
		t.Fatalf("modals = %v", ta.modalNames())
	}
	ta.typeText("x") // the hotkey of the entry
	ta.waitFor("the command to run", func() bool { return len(*ran) == 1 })
	got := (*ran)[0]
	if !reflect.DeepEqual(got.argv, []string{"sh", "-c", "echo 'zz.txt'"}) || got.dir != ta.dir {
		t.Errorf("ran %+v", got)
	}
}

func TestUserMenuReportsABrokenFile(t *testing.T) {
	ta, dir := customApp(t)
	if err := os.WriteFile(filepath.Join(dir, "menu.toml"), []byte("[[entry\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ta.key(tcell.KeyCtrlU)
	if !ta.hasModal("error") || ta.hasModal("usermenu") {
		t.Errorf("modals = %v", ta.modalNames())
	}
}

func TestFileTypesOpenAndView(t *testing.T) {
	ran := recordCommands(t)
	ta, dir := customApp(t)
	types := "[[type]]\nmatch = \"*.pdf\"\nopen = \"xdg-open %f\"\nview = \"pdftotext %f -\"\n"
	if err := os.WriteFile(filepath.Join(dir, "filetypes.toml"), []byte(types), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ta.dir, "doc.pdf"), []byte("%PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ta.a.panels[0].Reload(); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	moveTo(t, ta, "doc.pdf")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the open command", func() bool { return len(*ran) == 1 })
	if got := (*ran)[0].argv[2]; got != "xdg-open 'doc.pdf'" {
		t.Errorf("open ran %q", got)
	}
	ta.key(tcell.KeyF3)
	ta.waitFor("the view command", func() bool { return len(*ran) == 2 })
	if got := (*ran)[1].argv[2]; got != "pdftotext 'doc.pdf' -" {
		t.Errorf("view ran %q", got)
	}
	if ta.hasModal("view") {
		t.Error("the internal viewer must not open")
	}
}

func TestThemeSwitchAndOverrides(t *testing.T) {
	ta, dir := customApp(t)
	// The classic theme is the default.
	if got := ta.a.panels[0].th.PanelBG; got != tcell.ColorNavy {
		t.Errorf("default panel colour = %v", got)
	}
	ta.a.app.QueueUpdate(func() { ta.a.applyTheme("mono") })
	ta.sync()
	if got := ta.a.panels[0].th.PanelBG; got != tcell.ColorBlack {
		t.Errorf("mono panel colour = %v", got)
	}
	// Overrides: a colour name, a hex value, and two mistakes.
	th, problems := themeFor("dark", map[string]string{"panel_bg": "navy", "dir_fg": "#ff8800", "nonsense": "red", "mark_fg": "notacolour"})
	if th.PanelBG != tcell.ColorNavy || th.DirFG != tcell.GetColor("#ff8800") {
		t.Errorf("overrides not applied: %v %v", th.PanelBG, th.DirFG)
	}
	if len(problems) != 2 || !strings.Contains(problems[0], "mark_fg") && !strings.Contains(problems[1], "mark_fg") {
		t.Errorf("problems = %v", problems)
	}
	_ = dir
}

func TestSettingsDialogChangesTheTheme(t *testing.T) {
	ta, _ := customApp(t)
	next := config.Default()
	next.Theme = "light"
	ta.a.app.QueueUpdate(func() { ta.a.applySettings(next) })
	ta.sync()
	if got := ta.a.panels[0].th.PanelBG; got != tcell.ColorWhite {
		t.Errorf("light panel colour = %v", got)
	}
}

func TestEveryThemeHasFullColours(t *testing.T) {
	for _, name := range ThemeNames {
		th := builtinTheme(name)
		for key, c := range themeFields(&th) {
			if *c == tcell.ColorDefault {
				t.Errorf("theme %s: %s is not set", name, key)
			}
		}
	}
}

func TestPanelizeShowsTheHitsAndLeaves(t *testing.T) {
	ta := startTestApp(t, config.Default())
	for _, p := range []string{"one/hit-a.txt", "two/hit-b.txt"} {
		full := filepath.Join(ta.dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ta.key(tcell.KeyCtrlF)
	ta.typeText("hit-")
	ta.key(tcell.KeyEnter)
	ta.waitFor("both hits", func() bool { _, _, ok := findAbove(ta, "2 found"); return ok })
	ta.clickAbove(" Panelize ")
	ta.waitFor("the list in the panel", func() bool {
		_, path, names := ta.panelState(0)
		return path == "/" && slices.Contains(names, "hit-a.txt") && slices.Contains(names, "hit-b.txt")
	})
	if _, ok := ta.a.panels[0].FS().(*vfs.Panelized); !ok {
		t.Fatal("the panel does not show a list")
	}
	// F3 shows the file behind the entry, not something in the list's root.
	moveTo(t, ta, "hit-b.txt")
	ta.key(tcell.KeyF3)
	ta.waitFor("the viewer", func() bool { return ta.hasModal("view") })
	ta.key(tcell.KeyEscape)
	// ".." leaves the list again.
	ta.key(tcell.KeyBackspace2)
	ta.waitFor("the directory again", func() bool {
		_, path, _ := ta.panelState(0)
		return path == ta.dir
	})
}

func TestThoroughCompareFindsDifferingContent(t *testing.T) {
	other := t.TempDir()
	ta := startTestAppOpts(t, config.Default(), func(o *Options) { o.StartDirs[1] = other })
	write := func(dir, name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Same size and time, different content: only the thorough method sees it.
	write(ta.dir, "same.txt", "abcd")
	write(other, "same.txt", "abcd")
	write(ta.dir, "differs.txt", "abcd")
	write(other, "differs.txt", "abce")
	when := fileTime(t, filepath.Join(ta.dir, "same.txt"))
	for _, p := range []string{filepath.Join(ta.dir, "differs.txt"), filepath.Join(other, "same.txt"), filepath.Join(other, "differs.txt")} {
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range ta.a.panels {
		if err := p.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	ta.sync()
	ta.key(tcell.KeyCtrlK)
	ta.clickAbove(" Thorough ")
	ta.waitFor("the result", func() bool { return ta.hasModal("info") })
	l := markedNames(ta, 0)
	if !contains(l, "differs.txt") || contains(l, "same.txt") {
		t.Errorf("left marks = %v", l)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
