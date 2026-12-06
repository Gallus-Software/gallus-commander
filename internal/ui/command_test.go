package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
)

func TestExpandCommand(t *testing.T) {
	cases := []struct {
		in, current string
		sel         []string
		want        string
	}{
		{"ls -l %f", "a b.txt", nil, "ls -l 'a b.txt'"},
		{"tar cf x.tar %s", "c", []string{"a", "it's"}, `tar cf x.tar 'a' 'it'\''s'`},
		{"echo 100%% %x", "c", nil, "echo 100% %x"},
		{"echo %f", "", nil, "echo "},
		{"50%", "", nil, "50%"},
	}
	for _, c := range cases {
		if got := expandCommand(c.in, c.current, c.sel); got != c.want {
			t.Errorf("expandCommand(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

type ranCommand struct {
	dir   string
	argv  []string
	pause bool
}

func recordCommands(t *testing.T) *[]ranCommand {
	t.Helper()
	var ran []ranCommand
	old := runInTerminal
	runInTerminal = func(_ *App, dir string, argv []string, pause bool) error {
		ran = append(ran, ranCommand{dir, argv, pause})
		return nil
	}
	t.Cleanup(func() { runInTerminal = old })
	return &ran
}

func TestCtrlXRunsTheCommandInThePanelDirectory(t *testing.T) {
	ran := recordCommands(t)
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyCtrlX)
	if !ta.cmdlineHasFocus() {
		t.Fatal("Ctrl+X must move into the command line")
	}
	ta.typeText("echo hi")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the command to run", func() bool { return len(*ran) == 1 })
	got := (*ran)[0]
	if got.dir != ta.dir || !reflect.DeepEqual(got.argv, []string{"sh", "-c", "echo hi"}) || !got.pause {
		t.Errorf("ran %+v", got)
	}
	if ta.cmdlineHasFocus() {
		t.Error("the keys must be back in the panel")
	}
	// Up in the line brings the last command back.
	ta.key(tcell.KeyCtrlX)
	ta.key(tcell.KeyUp)
	if got := ta.cmdlineText(); got != "echo hi" {
		t.Errorf("history gave %q", got)
	}
	ta.key(tcell.KeyEscape)
	if ta.cmdlineHasFocus() || len(ta.modalNames()) != 0 {
		t.Error("Esc must leave the line without asking to quit")
	}
}

func TestCommandLineCdChangesTheDirectory(t *testing.T) {
	ran := recordCommands(t)
	ta := startTestApp(t, config.Default())
	sub := filepath.Join(ta.dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ta.a.panels[0].Reload(); err != nil {
		t.Fatal(err)
	}
	ta.key(tcell.KeyCtrlX)
	ta.typeText("cd sub")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the new directory", func() bool {
		_, path, _ := ta.panelState(0)
		return filepath.ToSlash(path) == filepath.ToSlash(sub)
	})
	if len(*ran) != 0 {
		t.Errorf("a plain cd must not start a shell: %+v", *ran)
	}
}

func TestCdTarget(t *testing.T) {
	cases := []struct {
		line, want string
		ok         bool
	}{
		{"cd", "/home/u", true},
		{"cd ~", "/home/u", true},
		{"cd ~/x", "/home/u/x", true},
		{"cd /etc", "/etc", true},
		{"cd sub", "/cur/sub", true},
		{"cd 'sub'", "/cur/sub", true},
		{"cd a && ls", "", false},
		{"cd a b", "", false},
		{"ls", "", false},
	}
	for _, c := range cases {
		got, ok := cdTarget(c.line, "/home/u", "/cur")
		if ok != c.ok || got != c.want {
			t.Errorf("cdTarget(%q) = %q, %v; want %q, %v", c.line, got, ok, c.want, c.ok)
		}
	}
}

func (ta *testApp) cmdlineHasFocus() bool {
	var r bool
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() { r = ta.a.cmdlineFocused(); close(done) })
	<-done
	return r
}

func (ta *testApp) cmdlineText() string {
	var r string
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() { r = ta.a.cmdline.GetText(); close(done) })
	<-done
	return r
}

func TestCtrlOOpensTheShell(t *testing.T) {
	ran := recordCommands(t)
	oldEnv := getenv
	getenv = func(k string) string {
		if k == "SHELL" {
			return "/bin/zsh"
		}
		return ""
	}
	t.Cleanup(func() { getenv = oldEnv })
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyCtrlO)
	ta.waitFor("the shell", func() bool { return len(*ran) == 1 })
	got := (*ran)[0]
	if got.dir != ta.dir || !reflect.DeepEqual(got.argv, []string{"/bin/zsh"}) || got.pause {
		t.Errorf("ran %+v", got)
	}
}
