package search

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"guisan/internal/vfs"
)

func tree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"a.txt":            "Hello World",
		"b.log":            "nothing here",
		"sub/c.TXT":        "say hello again",
		"sub/deep/d.txt":   "x",
		"sub/deep/e.bin":   "hello\x00binary",
		"other/readme.md":  "HELLO",
		"other/notes.text": "world",
	}
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func run(t *testing.T, root string, opt Options) ([]string, Stats) {
	t.Helper()
	var got []string
	st, err := Run(context.Background(), vfs.NewLocal(), root, opt, func(r Result) {
		rel, _ := filepath.Rel(root, filepath.Join(r.Dir, r.Entry.Name))
		got = append(got, filepath.ToSlash(rel))
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	return got, st
}

func TestByNameWildcardAndSubstring(t *testing.T) {
	root := tree(t)
	cases := map[string]string{
		"*.txt":      "a.txt sub/c.TXT sub/deep/d.txt", // whole name, any case
		"*.txt;*.md": "a.txt other/readme.md sub/c.TXT sub/deep/d.txt",
		"read":       "other/readme.md", // no wildcard: contained in the name
		"sub":        "sub",             // directories match by name too
		"":           "",                // checked below
	}
	for pattern, want := range cases {
		if pattern == "" {
			continue
		}
		got, _ := run(t, root, Options{Name: pattern})
		if strings.Join(got, " ") != want {
			t.Errorf("%q: got %v, want %q", pattern, got, want)
		}
	}
	all, st := run(t, root, Options{})
	if len(all) != 10 || st.Found != 10 { // 7 files and 3 directories
		t.Errorf("empty pattern found %d (%v)", len(all), all)
	}
}

func TestByContent(t *testing.T) {
	root := tree(t)
	got, _ := run(t, root, Options{Text: "hello"})
	if want := "a.txt other/readme.md sub/c.TXT"; strings.Join(got, " ") != want {
		t.Errorf("case-insensitive: got %v, want %q (binary files never match)", got, want)
	}
	got, _ = run(t, root, Options{Text: "hello", CaseSensitive: true})
	if want := "sub/c.TXT"; strings.Join(got, " ") != want {
		t.Errorf("case-sensitive: got %v, want %q", got, want)
	}
	got, _ = run(t, root, Options{Name: "*.txt", Text: "hello"})
	if want := "a.txt sub/c.TXT"; strings.Join(got, " ") != want {
		t.Errorf("name and content: got %v, want %q", got, want)
	}
}

func TestContentAcrossChunkBoundary(t *testing.T) {
	root := t.TempDir()
	data := append(bytes.Repeat([]byte("a"), 64<<10-3), []byte("NEEDLE")...) // splits at the chunk edge
	if err := os.WriteFile(filepath.Join(root, "big.txt"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, _ := run(t, root, Options{Text: "needle"})
	if len(got) != 1 {
		t.Errorf("got %v, want the file", got)
	}
}

func TestMaxResultsAndFileSize(t *testing.T) {
	root := tree(t)
	got, st := run(t, root, Options{MaxResults: 2})
	if len(got) != 2 || !st.Truncated {
		t.Errorf("got %v, truncated = %v", got, st.Truncated)
	}
	got, _ = run(t, root, Options{Text: "hello", MaxFileSize: 4})
	if len(got) != 0 {
		t.Errorf("files above the limit must not be searched, got %v", got)
	}
}

func TestCancel(t *testing.T) {
	root := tree(t)
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	_, err := Run(ctx, vfs.NewLocal(), root, Options{}, func(Result) {
		n++
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if n != 1 {
		t.Errorf("%d results after cancelling, want 1", n)
	}
}

func TestUnreadableRootIsSkippedNotFatal(t *testing.T) {
	_, st := run(t, filepath.Join(t.TempDir(), "missing"), Options{})
	if st.Skipped != 1 || st.Found != 0 {
		t.Errorf("stats = %+v", st)
	}
}

func TestMidnightCommanderOptions(t *testing.T) {
	root := tree(t)
	if err := os.WriteFile(filepath.Join(root, ".hidden.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	join := func(l []string) string { return strings.Join(l, " ") }

	// Regular expressions for the name, matching anywhere in it.
	got, _ := run(t, root, Options{Name: `^[a-c]\.(txt|log)$`, Regex: true})
	if join(got) != "a.txt b.log sub/c.TXT" {
		t.Errorf("regex name = %v", got)
	}
	// Case sensitive names.
	got, _ = run(t, root, Options{Name: "*.TXT", NameCase: true})
	if join(got) != "sub/c.TXT" {
		t.Errorf("case sensitive name = %v", got)
	}
	// A regular expression in the content, case sensitive.
	got, _ = run(t, root, Options{Text: `^say\s+hello`, Regex: true, CaseSensitive: true, Name: `(?i).txt$`})
	if join(got) != "sub/c.TXT" {
		t.Errorf("regex text = %v", got)
	}
	// Not recursive, skipping hidden files.
	got, _ = run(t, root, Options{Name: "*.txt", NoRecursive: true, SkipHidden: true})
	if join(got) != "a.txt" {
		t.Errorf("flat = %v", got)
	}
	got, _ = run(t, root, Options{Name: "*.txt", NoRecursive: true})
	if join(got) != ".hidden.txt a.txt" {
		t.Errorf("flat with hidden = %v", got)
	}
	// Size limits (a.txt has 11 bytes, b.log 12); directories never match.
	got, _ = run(t, root, Options{MinSize: 11, MaxSize: 11})
	if join(got) != "a.txt" {
		t.Errorf("size = %v", got)
	}
	// Files that do not contain the text.
	got, _ = run(t, root, Options{Text: "hello", NotContaining: true, Name: "*.txt"})
	if join(got) != "sub/deep/d.txt" {
		t.Errorf("not containing = %v", got)
	}
	// A broken expression is reported, nothing is searched.
	if _, err := Run(context.Background(), vfs.NewLocal(), root, Options{Name: "(", Regex: true}, func(Result) {}); err == nil {
		t.Error("an invalid expression was accepted")
	}
}
