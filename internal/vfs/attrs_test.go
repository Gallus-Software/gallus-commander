package vfs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestModeText(t *testing.T) {
	for _, c := range []struct {
		octal, symbolic string
		mode            fs.FileMode
	}{
		{"644", "rw-r--r--", 0o644},
		{"755", "rwxr-xr-x", 0o755},
		{"4755", "rwsr-xr-x", 0o755 | fs.ModeSetuid},
		{"2770", "rwxrws---", 0o770 | fs.ModeSetgid},
		{"1777", "rwxrwxrwt", 0o777 | fs.ModeSticky},
		{"4644", "rwSr--r--", 0o644 | fs.ModeSetuid},
	} {
		got, err := ParseMode(c.octal)
		if err != nil || got != c.mode {
			t.Errorf("ParseMode(%q) = %v, %v; want %v", c.octal, got, err, c.mode)
		}
		if f := FormatMode(c.mode); f != c.octal {
			t.Errorf("FormatMode(%v) = %q, want %q", c.mode, f, c.octal)
		}
		if s := SymbolicMode(c.mode); s != c.symbolic {
			t.Errorf("SymbolicMode(%v) = %q, want %q", c.mode, s, c.symbolic)
		}
	}
	for _, bad := range []string{"", "8", "abc", "17777", "-1"} {
		if _, err := ParseMode(bad); err == nil {
			t.Errorf("ParseMode(%q) succeeded", bad)
		}
	}
}

// recordingFS is the local file system that records permission changes.
type recordingFS struct {
	Local
	calls []string
}

func (r *recordingFS) Chmod(p string, m fs.FileMode) error {
	r.calls = append(r.calls, "chmod "+filepath.Base(p)+" "+FormatMode(m))
	return nil
}

func (r *recordingFS) Chown(p string, uid, gid int) error {
	r.calls = append(r.calls, "chown "+filepath.Base(p)+" "+strconv.Itoa(uid)+":"+strconv.Itoa(gid))
	return nil
}

func tree(t *testing.T) string {
	dir := t.TempDir()
	for _, p := range []string{"top/a.txt", "top/sub/b.txt"} {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSetAttrsRecursiveHandlesChildrenBeforeTheirDirectory(t *testing.T) {
	dir := tree(t)
	r := &recordingFS{}
	mode := fs.FileMode(0o750)
	var last Progress
	_, err := SetAttrs(context.Background(), r, []string{filepath.Join(dir, "top")}, AttrSpec{Mode: &mode, Recursive: true},
		Options{OnProgress: func(p Progress) { last = p }})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(r.calls, ",")
	if got != "chmod a.txt 750,chmod b.txt 750,chmod sub 750,chmod top 750" {
		t.Errorf("calls = %s", got)
	}
	if last.FilesDone != 4 || last.FilesTotal != 4 {
		t.Errorf("progress = %+v, want 4 of 4", last)
	}
}

func TestSetAttrsWithoutRecursionTouchesOnlyTheGivenPaths(t *testing.T) {
	dir := tree(t)
	r := &recordingFS{}
	mode := fs.FileMode(0o700)
	if _, err := SetAttrs(context.Background(), r, []string{filepath.Join(dir, "top")}, AttrSpec{Mode: &mode}, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.calls, ","); got != "chmod top 700" {
		t.Errorf("calls = %s", got)
	}
}

func TestSetAttrsKeepsTheOwnerThatWasNotAskedFor(t *testing.T) {
	dir := tree(t)
	r := &recordingFS{}
	uid := 5
	e, _ := r.Stat(filepath.Join(dir, "top", "a.txt"))
	if !e.HasOwner {
		t.Skip("this system reports no numeric owners")
	}
	if _, err := SetAttrs(context.Background(), r, []string{filepath.Join(dir, "top", "a.txt")}, AttrSpec{UID: &uid}, Options{}); err != nil {
		t.Fatal(err)
	}
	want := "chown a.txt 5:" + strconv.Itoa(e.GID)
	if len(r.calls) != 1 || r.calls[0] != want {
		t.Errorf("calls = %v, want %q (the group is kept)", r.calls, want)
	}
}

// plainFS hides the optional interfaces.
type plainFS struct{ FS }

func TestSetAttrsOnAFileSystemThatCannotSaysSo(t *testing.T) {
	mode := fs.FileMode(0o644)
	_, err := SetAttrs(context.Background(), plainFS{NewLocal()}, []string{t.TempDir()}, AttrSpec{Mode: &mode}, Options{})
	if !errors.Is(err, ErrAttrsUnsupported) {
		t.Errorf("err = %v, want ErrAttrsUnsupported", err)
	}
}

func TestSetAttrsCancelled(t *testing.T) {
	dir := tree(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mode := fs.FileMode(0o700)
	if _, err := SetAttrs(ctx, &recordingFS{}, []string{filepath.Join(dir, "top")}, AttrSpec{Mode: &mode, Recursive: true}, Options{}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want cancelled", err)
	}
}
