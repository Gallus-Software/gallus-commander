package ui

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
)

func markedNames(ta *testApp, i int) []string {
	var out []string
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() {
		p := ta.a.panels[i]
		for n := range p.marked {
			out = append(out, n)
		}
		close(done)
	})
	<-done
	sort.Strings(out)
	return out
}

func TestCtrlKMarksTheDifferences(t *testing.T) {
	other := t.TempDir()
	ta := startTestAppOpts(t, config.Default(), func(o *Options) { o.StartDirs[1] = other })
	write := func(dir, name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(ta.dir, "left-only.txt", "l")
	write(ta.dir, "both.txt", "same")
	write(other, "both.txt", "same")
	write(other, "right-only.txt", "r")
	if err := os.Chtimes(filepath.Join(other, "both.txt"), fileTime(t, filepath.Join(ta.dir, "both.txt")), fileTime(t, filepath.Join(ta.dir, "both.txt"))); err != nil {
		t.Fatal(err)
	}
	for _, p := range ta.a.panels {
		if err := p.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	ta.sync()
	ta.key(tcell.KeyCtrlK)
	ta.key(tcell.KeyEnter) // the quick method
	if !ta.hasModal("info") {
		t.Fatalf("modals = %v", ta.modalNames())
	}
	// The test directory holds other files of its own; only the pair matters.
	if l := markedNames(ta, 0); !slices.Contains(l, "left-only.txt") || slices.Contains(l, "both.txt") {
		t.Errorf("left marks = %v", l)
	}
	if r := markedNames(ta, 1); !slices.Contains(r, "right-only.txt") || slices.Contains(r, "both.txt") {
		t.Errorf("right marks = %v", r)
	}
}

func fileTime(t *testing.T, p string) (tm time.Time) {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}
