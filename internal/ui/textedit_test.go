package ui

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"guisan/internal/vfs"
)

func TestPrepareEditText(t *testing.T) {
	text, crlf, err := prepareEditText([]byte("a\nb\n"))
	if err != nil || crlf || text != "a\nb\n" {
		t.Errorf("LF file: %q crlf=%v err=%v", text, crlf, err)
	}
	text, crlf, err = prepareEditText([]byte("a\r\nb\r\n"))
	if err != nil || !crlf || text != "a\nb\n" {
		t.Errorf("CRLF file: %q crlf=%v err=%v", text, crlf, err)
	}
	if _, _, err = prepareEditText([]byte{'a', 0, 'b'}); !errors.Is(err, errEditBinary) {
		t.Errorf("binary: got %v", err)
	}
	if _, _, err = prepareEditText([]byte{0xe4, 0xf6}); !errors.Is(err, errEditNotUTF8) {
		t.Errorf("latin-1: got %v", err)
	}
	text, _, err = prepareEditText([]byte("grüezi\n"))
	if err != nil || text != "grüezi\n" {
		t.Errorf("UTF-8: %q err=%v", text, err)
	}
}

func TestEncodeRestoresLineEndings(t *testing.T) {
	original := []byte("a\r\nb\r\n")
	text, crlf, err := prepareEditText(original)
	if err != nil {
		t.Fatal(err)
	}
	if got := encodeEditText(text, crlf); string(got) != string(original) {
		t.Errorf("round trip changed the file: %q", got)
	}
	if got := encodeEditText("a\nb\n", false); string(got) != "a\nb\n" {
		t.Errorf("LF file changed: %q", got)
	}
}

func TestSearchText(t *testing.T) {
	text := "alpha beta\nGamma beta"
	cases := []struct {
		name       string
		term       string
		from       int
		start, end int
		ok         bool
	}{
		{"first match", "beta", 0, 6, 10, true},
		{"next match after the first", "beta", 10, 17, 21, true},
		{"ignores case", "gamma", 0, 11, 16, true},
		{"wraps around", "alpha", 5, 0, 5, true},
		{"not found", "delta", 0, 0, 0, false},
		{"empty term", "", 0, 0, 0, false},
		{"match straddling the start offset is found on wrap", "beta", 8, 17, 21, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, e, ok := searchText(text, c.term, c.from)
			if ok != c.ok || (ok && (s != c.start || e != c.end)) {
				t.Errorf("got %d,%d,%v want %d,%d,%v", s, e, ok, c.start, c.end, c.ok)
			}
		})
	}
}

func TestWriteFileReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(path, []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(vfs.NewLocal(), path, 0o640, []byte("new content"), false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "new content" {
		t.Errorf("content = %q err=%v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("temporary file left behind: %v", entries)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Errorf("permissions = %o, want 640", info.Mode().Perm())
		}
	}
}

func TestWriteFileThroughSymlinkKeepsTheLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "real.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(real, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(vfs.NewLocal(), link, 0o644, []byte("new"), true); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(link); err != nil || target != real {
		t.Errorf("the link was replaced: target=%q err=%v", target, err)
	}
	if got, _ := os.ReadFile(real); string(got) != "new" {
		t.Errorf("real file = %q", got)
	}
}
