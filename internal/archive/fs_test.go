package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"guisan/internal/vfs"
)

// makeArchive packs the sample tree and returns the archive path.
func makeArchive(t *testing.T, format Format) string {
	t.Helper()
	src := sampleTree(t)
	arch := filepath.Join(t.TempDir(), "x"+format.Ext())
	if _, err := Pack(context.Background(), vfs.NewLocal(), src, []string{"a.txt", "sub", "empty"}, vfs.NewLocal(), arch, format, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	return arch
}

func mount(t *testing.T, host vfs.FS, arch string) *FS {
	t.Helper()
	a, err := Mount(context.Background(), host, arch, vfs.Options{})
	if err != nil {
		t.Fatalf("Mount: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func names(t *testing.T, fsys vfs.FS, dir string) string {
	t.Helper()
	list, err := fsys.List(dir)
	if err != nil {
		t.Fatalf("List(%q): %v", dir, err)
	}
	var out []string
	for _, e := range list {
		n := e.Name
		if e.IsDir {
			n += "/"
		}
		out = append(out, n)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

func readAll(t *testing.T, fsys vfs.FS, p string) string {
	t.Helper()
	r, err := fsys.Open(p)
	if err != nil {
		t.Fatalf("Open(%q): %v", p, err)
	}
	defer r.Close()
	var b bytes.Buffer
	if _, err := b.ReadFrom(r); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestMountListsAndReads(t *testing.T) {
	local := vfs.NewLocal()
	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			a := mount(t, local, makeArchive(t, format))
			if got := names(t, a, "/"); got != "a.txt empty/ sub/" {
				t.Errorf("root = %q", got)
			}
			if got := names(t, a, "/sub"); got != "b.txt deep/" {
				t.Errorf("sub = %q", got)
			}
			if got := readAll(t, a, "/sub/b.txt"); got != "beta" {
				t.Errorf("b.txt = %q", got)
			}
			if got := readAll(t, a, "/a.txt"); got != "alpha" {
				t.Errorf("a.txt = %q", got)
			}
			if got := readAll(t, a, "/sub/deep/c.txt"); len(got) != 600_000 {
				t.Errorf("c.txt has %d bytes", len(got))
			}
			if e, err := a.Stat("/sub"); err != nil || !e.IsDir {
				t.Errorf("Stat(/sub) = %+v, %v", e, err)
			}
			if _, err := a.Stat("/nope"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Stat(/nope) err = %v", err)
			}
		})
	}
}

func TestCopyOutOfAnArchive(t *testing.T) {
	local := vfs.NewLocal()
	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			a := mount(t, local, makeArchive(t, format))
			dst := t.TempDir()
			items := []vfs.Item{{Src: "/sub/b.txt", Dst: filepath.Join(dst, "b.txt")}, {Src: "/sub/deep", Dst: filepath.Join(dst, "deep")}}
			if _, err := vfs.Copy(context.Background(), a, local, items, vfs.Options{}); err != nil {
				t.Fatalf("Copy: %v", err)
			}
			if read(t, filepath.Join(dst, "b.txt")) != "beta" || len(read(t, filepath.Join(dst, "deep", "c.txt"))) != 600_000 {
				t.Error("copied content differs")
			}
		})
	}
}

func TestCopyIntoAnArchiveAndFlush(t *testing.T) {
	local := vfs.NewLocal()
	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			arch := makeArchive(t, format)
			a := mount(t, local, arch)
			extra := t.TempDir()
			write(t, filepath.Join(extra, "new.txt"), "brand new")
			write(t, filepath.Join(extra, "dir", "inner.txt"), "inner")
			items := []vfs.Item{
				{Src: filepath.Join(extra, "new.txt"), Dst: "/sub/new.txt"},
				{Src: filepath.Join(extra, "dir"), Dst: "/dir"},
				{Src: filepath.Join(extra, "new.txt"), Dst: "/a.txt"}, // replaces an existing file
			}
			if _, err := vfs.Copy(context.Background(), local, a, items, vfs.Options{}); err != nil {
				t.Fatalf("Copy: %v", err)
			}
			if !a.Dirty() {
				t.Fatal("the archive is not marked as changed")
			}
			// The change is visible before it is written.
			if got := readAll(t, a, "/sub/new.txt"); got != "brand new" {
				t.Errorf("new.txt = %q", got)
			}
			if err := a.Flush(context.Background(), vfs.Options{}); err != nil {
				t.Fatalf("Flush: %v", err)
			}
			if a.Dirty() {
				t.Error("still dirty after Flush")
			}
			if _, err := os.Stat(arch + ".gcom-new"); err == nil {
				t.Error("the temporary new archive was left behind")
			}

			// A fresh mount of the file sees everything, old and new.
			b := mount(t, local, arch)
			if got := names(t, b, "/"); got != "a.txt dir/ empty/ sub/" {
				t.Errorf("root after Flush = %q", got)
			}
			if got := readAll(t, b, "/a.txt"); got != "brand new" {
				t.Errorf("a.txt = %q, want it replaced", got)
			}
			if got := readAll(t, b, "/dir/inner.txt"); got != "inner" {
				t.Errorf("inner.txt = %q", got)
			}
			if got := readAll(t, b, "/sub/b.txt"); got != "beta" {
				t.Errorf("b.txt = %q, an old entry was damaged", got)
			}
			if got := readAll(t, b, "/sub/deep/c.txt"); len(got) != 600_000 {
				t.Errorf("c.txt has %d bytes", len(got))
			}
			// The mounted archive keeps working after the rewrite.
			if got := readAll(t, a, "/sub/new.txt"); got != "brand new" {
				t.Errorf("new.txt through the old mount = %q", got)
			}
		})
	}
}

func TestDeleteInsideAnArchive(t *testing.T) {
	local := vfs.NewLocal()
	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			arch := makeArchive(t, format)
			a := mount(t, local, arch)
			if err := vfs.Delete(context.Background(), a, []string{"/sub/deep", "/a.txt"}, vfs.Options{}); err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if err := a.Flush(context.Background(), vfs.Options{}); err != nil {
				t.Fatalf("Flush: %v", err)
			}
			b := mount(t, local, arch)
			if got := names(t, b, "/"); got != "empty/ sub/" {
				t.Errorf("root = %q", got)
			}
			if got := names(t, b, "/sub"); got != "b.txt" {
				t.Errorf("sub = %q", got)
			}
			if got := readAll(t, b, "/sub/b.txt"); got != "beta" {
				t.Errorf("b.txt = %q", got)
			}
		})
	}
}

func TestMkdirAndMoveInsideAnArchive(t *testing.T) {
	local := vfs.NewLocal()
	arch := makeArchive(t, TarGz)
	a := mount(t, local, arch)
	if err := vfs.MkdirAll(a, "/new/deeper", 0o755); err != nil {
		t.Fatal(err)
	}
	// Renaming is not supported, so a move copies and deletes.
	if _, err := vfs.Move(context.Background(), a, a, []vfs.Item{{Src: "/a.txt", Dst: "/new/deeper/a.txt"}}, vfs.Options{}); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := a.Flush(context.Background(), vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	b := mount(t, local, arch)
	if got := names(t, b, "/"); got != "empty/ new/ sub/" {
		t.Errorf("root = %q", got)
	}
	if got := readAll(t, b, "/new/deeper/a.txt"); got != "alpha" {
		t.Errorf("moved file = %q", got)
	}
	if err := a.Rename("/sub", "/sub2"); !errors.Is(err, ErrRenameUnsupported) {
		t.Errorf("Rename err = %v", err)
	}
}

func TestFlushKeepsEntriesThatAreNotShown(t *testing.T) {
	local := vfs.NewLocal()
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "link", Linkname: "a.txt", Mode: 0o777})
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "a.txt", Size: 1, Mode: 0o644})
	_, _ = tw.Write([]byte("a"))
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "../evil.txt", Size: 1, Mode: 0o644})
	_, _ = tw.Write([]byte("e"))
	_ = tw.Close()
	_ = gz.Close()
	arch := filepath.Join(t.TempDir(), "odd.tar.gz")
	write(t, arch, raw.String())

	a := mount(t, local, arch)
	if got := names(t, a, "/"); got != "a.txt" {
		t.Fatalf("root = %q, the link and the unsafe entry must not be shown", got)
	}
	extra := filepath.Join(t.TempDir(), "n.txt")
	write(t, extra, "n")
	if _, err := vfs.Copy(context.Background(), local, a, []vfs.Item{{Src: extra, Dst: "/n.txt"}}, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Flush(context.Background(), vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(arch)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	var got []string
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		got = append(got, h.Name)
	}
	if strings.Join(got, ",") != "link,a.txt,../evil.txt,n.txt" {
		t.Errorf("entries after Flush = %v", got)
	}
}

func TestMountHostWithoutRandomAccess(t *testing.T) {
	local := vfs.NewLocal()
	for _, format := range Formats {
		t.Run(format.Ext(), func(t *testing.T) {
			arch := makeArchive(t, format)
			host := streamOnly{local}
			a := mount(t, host, arch)
			if got := readAll(t, a, "/sub/b.txt"); got != "beta" {
				t.Errorf("b.txt = %q", got)
			}
			extra := filepath.Join(t.TempDir(), "n.txt")
			write(t, extra, "n")
			if _, err := vfs.Copy(context.Background(), local, a, []vfs.Item{{Src: extra, Dst: "/n.txt"}}, vfs.Options{}); err != nil {
				t.Fatal(err)
			}
			if err := a.Flush(context.Background(), vfs.Options{}); err != nil {
				t.Fatalf("Flush: %v", err)
			}
			if got := readAll(t, a, "/n.txt"); got != "n" {
				t.Errorf("n.txt after Flush = %q", got)
			}
		})
	}
}

func TestMountOfABrokenArchiveFails(t *testing.T) {
	local := vfs.NewLocal()
	for _, name := range []string{"bad.zip", "bad.tar.gz"} {
		p := filepath.Join(t.TempDir(), name)
		write(t, p, "this is not an archive")
		if _, err := Mount(context.Background(), local, p, vfs.Options{}); err == nil {
			t.Errorf("%s: Mount succeeded", name)
		}
	}
}

func TestMountCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Mount(ctx, vfs.NewLocal(), makeArchive(t, TarGz), vfs.Options{}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want cancelled", err)
	}
}

// TestTemporaryFilesAreRemovedOnClose checks that the temporary copy of a
// tar.gz archive and the staged files do not outlive the mount.
func TestTemporaryFilesAreRemovedOnClose(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp) // Linux
	t.Setenv("TEMP", tmp)   // Windows
	t.Setenv("TMP", tmp)
	arch := makeArchive(t, TarGz)
	// The archive was made before the variables took effect only if it used
	// the old directory; Mount below is what counts.
	a, err := Mount(context.Background(), vfs.NewLocal(), arch, vfs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(t.TempDir(), "n.txt")
	write(t, extra, "n")
	if _, err := vfs.Copy(context.Background(), vfs.NewLocal(), a, []vfs.Item{{Src: extra, Dst: "/n.txt"}}, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(tmp)
	if len(entries) == 0 {
		t.Fatal("expected a temporary copy and a staged file while the archive is mounted")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		var left []string
		for _, e := range entries {
			left = append(left, e.Name())
		}
		t.Errorf("temporary files left after Close: %v", left)
	}
}
