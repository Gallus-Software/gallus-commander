package vfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestCopyFileAndTree(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "a.txt"), "alpha")
	write(t, filepath.Join(root, "src", "sub", "b.txt"), "beta")
	dstDir := filepath.Join(root, "dst")
	if err := os.Mkdir(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var last Progress
	l := NewLocal()
	_, err := Copy(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "src"), Dst: filepath.Join(dstDir, "src")}},
		Options{OnProgress: func(p Progress) { last = p }})
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if got := read(t, filepath.Join(dstDir, "src", "a.txt")); got != "alpha" {
		t.Errorf("a.txt = %q", got)
	}
	if got := read(t, filepath.Join(dstDir, "src", "sub", "b.txt")); got != "beta" {
		t.Errorf("b.txt = %q", got)
	}
	if last.FilesTotal != 2 || last.FilesDone != 2 || last.BytesDone != 9 || last.BytesTotal != 9 {
		t.Errorf("progress = %+v", last)
	}
	if !exists(filepath.Join(root, "src", "a.txt")) {
		t.Error("copy must keep the source")
	}
}

func TestCopyRejectsIntoItselfAndSameFile(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "d", "f.txt"), "x")
	l := NewLocal()

	_, err := Copy(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "d"), Dst: filepath.Join(root, "d", "d")}}, Options{})
	if !errors.Is(err, ErrIntoItself) {
		t.Errorf("into itself: got %v", err)
	}
	_, err = Copy(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "d", "f.txt"), Dst: filepath.Join(root, "d", "f.txt")}}, Options{})
	if !errors.Is(err, ErrSameFile) {
		t.Errorf("same file: got %v", err)
	}
	if got := read(t, filepath.Join(root, "d", "f.txt")); got != "x" {
		t.Errorf("file was damaged: %q", got)
	}
}

func TestCopyConflictDecisions(t *testing.T) {
	cases := []struct {
		name     string
		decision Decision
		wantA    string
		wantB    string
		asked    int
	}{
		{"overwrite", Overwrite, "new-a", "new-b", 2},
		{"skip", Skip, "old-a", "old-b", 2},
		{"overwrite all", OverwriteAll, "new-a", "new-b", 1},
		{"skip all", SkipAll, "old-a", "old-b", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, "src", "a"), "new-a")
			write(t, filepath.Join(root, "src", "b"), "new-b")
			write(t, filepath.Join(root, "dst", "a"), "old-a")
			write(t, filepath.Join(root, "dst", "b"), "old-b")
			l := NewLocal()
			asked := 0
			_, err := Copy(context.Background(), l, l,
				[]Item{{Src: filepath.Join(root, "src"), Dst: filepath.Join(root, "dst")}},
				Options{Resolve: func(Entry, Entry, string) Decision { asked++; return c.decision }})
			if err != nil {
				t.Fatal(err)
			}
			if got := read(t, filepath.Join(root, "dst", "a")); got != c.wantA {
				t.Errorf("a = %q, want %q", got, c.wantA)
			}
			if got := read(t, filepath.Join(root, "dst", "b")); got != c.wantB {
				t.Errorf("b = %q, want %q", got, c.wantB)
			}
			if asked != c.asked {
				t.Errorf("asked %d times, want %d", asked, c.asked)
			}
		})
	}
}

func TestCopyCancelFromResolver(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "a"), "new")
	write(t, filepath.Join(root, "dst", "a"), "old")
	l := NewLocal()
	_, err := Copy(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "src"), Dst: filepath.Join(root, "dst")}},
		Options{Resolve: func(Entry, Entry, string) Decision { return Cancel }})
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("got %v, want ErrCancelled", err)
	}
	if got := read(t, filepath.Join(root, "dst", "a")); got != "old" {
		t.Errorf("target changed to %q", got)
	}
}

func TestCopyCancelledContext(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a"), "data")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l := NewLocal()
	_, err := Copy(ctx, l, l, []Item{{Src: filepath.Join(root, "a"), Dst: filepath.Join(root, "b")}}, Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if exists(filepath.Join(root, "b")) {
		t.Error("nothing should have been copied")
	}
}

func TestMoveRenames(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.txt"), "data")
	l := NewLocal()
	_, err := Move(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "a.txt"), Dst: filepath.Join(root, "b.txt")}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(root, "a.txt")) {
		t.Error("source still exists")
	}
	if got := read(t, filepath.Join(root, "b.txt")); got != "data" {
		t.Errorf("b.txt = %q", got)
	}
}

func TestMoveOntoExistingFileAsksAndKeepsSourceWhenSkipped(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.txt"), "new")
	write(t, filepath.Join(root, "b.txt"), "old")
	l := NewLocal()
	_, err := Move(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "a.txt"), Dst: filepath.Join(root, "b.txt")}},
		Options{Resolve: func(Entry, Entry, string) Decision { return Skip }})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(root, "b.txt")); got != "old" {
		t.Errorf("b.txt = %q, want old", got)
	}
	if !exists(filepath.Join(root, "a.txt")) {
		t.Error("a skipped file must stay at the source")
	}

	_, err = Move(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "a.txt"), Dst: filepath.Join(root, "b.txt")}},
		Options{Resolve: func(Entry, Entry, string) Decision { return Overwrite }})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(root, "b.txt")); got != "new" {
		t.Errorf("b.txt = %q, want new", got)
	}
	if exists(filepath.Join(root, "a.txt")) {
		t.Error("source should be gone after an overwriting move")
	}
}

func TestMoveDirectoryMergeKeepsSkippedFiles(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "same.txt"), "new")
	write(t, filepath.Join(root, "src", "only.txt"), "only")
	write(t, filepath.Join(root, "dst", "same.txt"), "old")
	l := NewLocal()
	_, err := Move(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "src"), Dst: filepath.Join(root, "dst")}},
		Options{Resolve: func(Entry, Entry, string) Decision { return Skip }})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(root, "dst", "only.txt")); got != "only" {
		t.Errorf("only.txt = %q", got)
	}
	if !exists(filepath.Join(root, "src", "same.txt")) {
		t.Error("skipped file must remain in the source directory")
	}
	if exists(filepath.Join(root, "src", "only.txt")) {
		t.Error("moved file must be removed from the source")
	}
}

func TestDeleteRecursive(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "d", "a"), "1")
	write(t, filepath.Join(root, "d", "sub", "b"), "2")
	write(t, filepath.Join(root, "f"), "3")
	var last Progress
	err := Delete(context.Background(), NewLocal(),
		[]string{filepath.Join(root, "d"), filepath.Join(root, "f")},
		Options{OnProgress: func(p Progress) { last = p }})
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(root, "d")) || exists(filepath.Join(root, "f")) {
		t.Error("entries still exist")
	}
	if last.FilesDone != last.FilesTotal || last.FilesTotal != 5 {
		t.Errorf("progress = %+v, want 5 of 5", last)
	}
}

func TestDeleteDoesNotFollowSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "real", "keep.txt"), "keep")
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := Delete(context.Background(), NewLocal(), []string{filepath.Join(root, "link")}, Options{}); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(root, "link")) {
		t.Error("link should be removed")
	}
	if got := read(t, filepath.Join(root, "real", "keep.txt")); got != "keep" {
		t.Errorf("link target was damaged: %q", got)
	}
}

func TestNestedSymlinkedDirectoriesAreReported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	write(t, filepath.Join(root, "src", "f"), "x")
	if err := os.Symlink(root, filepath.Join(root, "src", "loop")); err != nil {
		t.Fatal(err)
	}
	l := NewLocal()
	res, err := Copy(context.Background(), l, l,
		[]Item{{Src: filepath.Join(root, "src"), Dst: filepath.Join(root, "out")}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 1 || res.Skipped[0] != filepath.Join(root, "src", "loop") {
		t.Errorf("Skipped = %v", res.Skipped)
	}
}

func TestMkdirAll(t *testing.T) {
	root := t.TempDir()
	l := NewLocal()
	p := filepath.Join(root, "a", "b", "c")
	if err := MkdirAll(l, p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAll(l, p, 0o755); err != nil {
		t.Fatalf("second call must succeed: %v", err)
	}
	write(t, filepath.Join(root, "file"), "x")
	if err := MkdirAll(l, filepath.Join(root, "file"), 0o755); err == nil {
		t.Error("expected an error when a file is in the way")
	}
}
