package archive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"guisan/internal/vfs"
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

func sampleTree(t *testing.T) string {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), "alpha")
	write(t, filepath.Join(dir, "sub", "b.txt"), "beta")
	write(t, filepath.Join(dir, "sub", "deep", "c.txt"), strings.Repeat("c", 600_000))
	if err := os.MkdirAll(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDetect(t *testing.T) {
	for name, want := range map[string]Format{"x.zip": Zip, "X.ZIP": Zip, "x.tar": Tar, "x.tar.gz": TarGz, "x.TGZ": TarGz} {
		if got, ok := Detect(name); !ok || got != want {
			t.Errorf("Detect(%q) = %v, %v", name, got, ok)
		}
	}
	if _, ok := Detect("x.txt"); ok {
		t.Error("x.txt is no archive")
	}
	if got := StripExt("backup.tar.gz"); got != "backup" {
		t.Errorf("StripExt = %q", got)
	}
}

func TestRoundTripAllFormats(t *testing.T) {
	local := vfs.NewLocal()
	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			src := sampleTree(t)
			out := t.TempDir()
			arch := filepath.Join(out, "x"+format.Ext())
			var last vfs.Progress
			opts := vfs.Options{OnProgress: func(p vfs.Progress) { last = p }}
			if _, err := Pack(context.Background(), local, src, []string{"a.txt", "sub", "empty"}, local, arch, format, opts); err != nil {
				t.Fatalf("Pack: %v", err)
			}
			if last.FilesDone != 3 || last.BytesDone != int64(len("alpha")+len("beta")+600_000) {
				t.Errorf("pack progress = %+v", last)
			}
			dst := filepath.Join(t.TempDir(), "new", "target")
			if _, err := Unpack(context.Background(), local, arch, local, dst, vfs.Options{}); err != nil {
				t.Fatalf("Unpack: %v", err)
			}
			if got := read(t, filepath.Join(dst, "a.txt")); got != "alpha" {
				t.Errorf("a.txt = %q", got)
			}
			if got := read(t, filepath.Join(dst, "sub", "b.txt")); got != "beta" {
				t.Errorf("b.txt = %q", got)
			}
			if got := read(t, filepath.Join(dst, "sub", "deep", "c.txt")); len(got) != 600_000 {
				t.Errorf("c.txt has %d bytes", len(got))
			}
			if info, err := os.Stat(filepath.Join(dst, "empty")); err != nil || !info.IsDir() {
				t.Errorf("empty directory missing: %v", err)
			}
		})
	}
}

func TestPackLeavesOutTheArchiveItself(t *testing.T) {
	local := vfs.NewLocal()
	dir := sampleTree(t)
	arch := filepath.Join(dir, "all.tar")
	if _, err := Pack(context.Background(), local, dir, []string{"a.txt", "sub", "empty"}, local, arch, Tar, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	// Pack again: the existing archive lies inside the directory tree.
	if _, err := Pack(context.Background(), local, filepath.Dir(dir), []string{filepath.Base(dir)}, local, arch, Tar, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(arch)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(h.Name, "all.tar") {
			t.Errorf("the archive contains itself: %s", h.Name)
		}
	}
}

func TestPackAsksBeforeOverwritingAndCanSkip(t *testing.T) {
	local := vfs.NewLocal()
	src := sampleTree(t)
	arch := filepath.Join(t.TempDir(), "x.zip")
	write(t, arch, "old")
	asked := 0
	opts := vfs.Options{Resolve: func(_, _ vfs.Entry, _ string) vfs.Decision { asked++; return vfs.Skip }}
	if _, err := Pack(context.Background(), local, src, []string{"a.txt"}, local, arch, Zip, opts); err != nil {
		t.Fatal(err)
	}
	if asked != 1 || read(t, arch) != "old" {
		t.Errorf("asked %d times, archive = %q; want one question and the old file kept", asked, read(t, arch))
	}
	opts.Resolve = func(_, _ vfs.Entry, _ string) vfs.Decision { return vfs.Cancel }
	if _, err := Pack(context.Background(), local, src, []string{"a.txt"}, local, arch, Zip, opts); !errors.Is(err, vfs.ErrCancelled) {
		t.Errorf("err = %v, want cancelled", err)
	}
}

func TestCancelledPackRemovesThePartialArchive(t *testing.T) {
	local := vfs.NewLocal()
	src := sampleTree(t)
	arch := filepath.Join(t.TempDir(), "x.tar.gz")
	ctx, cancel := context.WithCancel(context.Background())
	opts := vfs.Options{OnProgress: func(vfs.Progress) { cancel() }}
	_, err := Pack(ctx, local, src, []string{"sub"}, local, arch, TarGz, opts)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want cancelled", err)
	}
	if _, serr := os.Stat(arch); !os.IsNotExist(serr) {
		t.Errorf("partial archive left behind: %v", serr)
	}
}

func TestUnpackRefusesUnsafePathsAndLinks(t *testing.T) {
	local := vfs.NewLocal()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range []tar.Header{
		{Typeflag: tar.TypeReg, Name: "../evil.txt", Size: 1, Mode: 0o644},
		{Typeflag: tar.TypeReg, Name: "/abs.txt", Size: 1, Mode: 0o644},
		{Typeflag: tar.TypeReg, Name: "ok/../../evil2.txt", Size: 1, Mode: 0o644},
		{Typeflag: tar.TypeSymlink, Name: "link", Linkname: "/etc"},
		{Typeflag: tar.TypeReg, Name: "fine.txt", Size: 1, Mode: 0o644},
	} {
		h := h
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte("x"))
		}
	}
	_ = tw.Close()
	base := t.TempDir()
	arch := filepath.Join(base, "bad.tar")
	write(t, arch, buf.String())
	dst := filepath.Join(base, "out")
	res, err := Unpack(context.Background(), local, arch, local, dst, vfs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 4 {
		t.Errorf("skipped = %v, want 4 entries", res.Skipped)
	}
	if read(t, filepath.Join(dst, "fine.txt")) != "x" {
		t.Error("the safe file was not extracted")
	}
	for _, p := range []string{filepath.Join(base, "evil.txt"), filepath.Join(base, "evil2.txt"), filepath.Join(dst, "link")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was created", p)
		}
	}

	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w1, _ := zw.Create("../zipevil.txt")
	_, _ = w1.Write([]byte("x"))
	w2, _ := zw.Create("good.txt")
	_, _ = w2.Write([]byte("y"))
	_ = zw.Close()
	zarch := filepath.Join(base, "bad.zip")
	write(t, zarch, zbuf.String())
	zdst := filepath.Join(base, "zout")
	res, err = Unpack(context.Background(), local, zarch, local, zdst, vfs.Options{})
	if err != nil || len(res.Skipped) != 1 {
		t.Fatalf("zip: err %v, skipped %v", err, res.Skipped)
	}
	if _, err := os.Stat(filepath.Join(base, "zipevil.txt")); err == nil {
		t.Error("zip-slip file was created")
	}
}

func TestUnpackAsksBeforeOverwriting(t *testing.T) {
	local := vfs.NewLocal()
	src := sampleTree(t)
	arch := filepath.Join(t.TempDir(), "x.zip")
	if _, err := Pack(context.Background(), local, src, []string{"a.txt"}, local, arch, Zip, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	write(t, filepath.Join(dst, "a.txt"), "mine")
	opts := vfs.Options{Resolve: func(_, _ vfs.Entry, _ string) vfs.Decision { return vfs.SkipAll }}
	if _, err := Unpack(context.Background(), local, arch, local, dst, opts); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dst, "a.txt")) != "mine" {
		t.Error("the existing file was overwritten although the answer was to skip")
	}
	if _, err := Unpack(context.Background(), local, arch, local, dst, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dst, "a.txt")) != "alpha" {
		t.Error("the file was not overwritten without a question")
	}
}

// streamOnly hides io.ReaderAt, like a remote file system does.
type streamOnly struct{ vfs.FS }

func (s streamOnly) Open(p string) (io.ReadCloser, error) {
	f, err := s.FS.Open(p)
	if err != nil {
		return nil, err
	}
	return struct{ io.ReadCloser }{f}, nil
}

func TestUnzipFromFileSystemWithoutRandomAccess(t *testing.T) {
	local := vfs.NewLocal()
	src := sampleTree(t)
	arch := filepath.Join(t.TempDir(), "x.zip")
	if _, err := Pack(context.Background(), local, src, []string{"sub"}, local, arch, Zip, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if _, err := Unpack(context.Background(), streamOnly{local}, arch, local, dst, vfs.Options{}); err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	if read(t, filepath.Join(dst, "sub", "b.txt")) != "beta" {
		t.Error("b.txt missing")
	}
}

func TestUnpackRejectsOtherFiles(t *testing.T) {
	local := vfs.NewLocal()
	f := filepath.Join(t.TempDir(), "x.txt")
	write(t, f, "no")
	if _, err := Unpack(context.Background(), local, f, local, t.TempDir(), vfs.Options{}); err == nil {
		t.Error("a text file is no archive")
	}
}
