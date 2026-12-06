package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/kdomanski/iso9660"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"

	"guisan/internal/vfs"
)

// The content every sample archive holds.
var sampleFiles = []struct{ name, content string }{
	{"a.txt", "alpha"},
	{"sub/b.txt", "beta"},
}

func sampleTar(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "sub/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	for _, f := range sampleFiles {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(f.content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func compressWith(t *testing.T, method string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	var w io.WriteCloser
	switch method {
	case "xz":
		xw, err := xz.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		w = xw
	case "zst":
		zw, err := zstd.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		w = zw
	case "gz":
		w = gzip.NewWriter(&buf)
	default:
		t.Fatal("unknown method", method)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func arMember(name string, data []byte) []byte {
	hdr := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8s%-10d`\n", name+"/", 0, 0, 0, "100644", len(data))
	out := append([]byte(hdr), data...)
	if len(data)%2 == 1 {
		out = append(out, '\n')
	}
	return out
}

func sampleDeb(t *testing.T) []byte {
	t.Helper()
	out := []byte("!<arch>\n")
	out = append(out, arMember("debian-binary", []byte("2.0\n"))...)
	out = append(out, arMember("control.tar.gz", compressWith(t, "gz", []byte("ignored")))...)
	out = append(out, arMember("data.tar.xz", compressWith(t, "xz", sampleTar(t)))...)
	return out
}

func cpioEntry(name string, mode int, data string) []byte {
	field := func(v int) string { return fmt.Sprintf("%08X", v) }
	nameBytes := name + "\x00"
	h := "070701" + field(1) + field(mode) + field(0) + field(0) + field(1) + field(0) +
		field(len(data)) + field(0) + field(0) + field(0) + field(0) + field(len(nameBytes)) + field(0)
	out := []byte(h + nameBytes)
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	out = append(out, data...)
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	return out
}

func sampleRPM(t *testing.T) []byte {
	t.Helper()
	var cpio []byte
	cpio = append(cpio, cpioEntry("./a.txt", 0o100644, "alpha")...)
	cpio = append(cpio, cpioEntry("./sub", 0o040755, "")...)
	cpio = append(cpio, cpioEntry("./sub/b.txt", 0o100644, "beta")...)
	cpio = append(cpio, cpioEntry("./link", 0o120777, "a.txt")...) // a symlink: never shown
	cpio = append(cpio, cpioEntry("TRAILER!!!", 0, "")...)

	lead := make([]byte, 96)
	copy(lead, []byte{0xed, 0xab, 0xee, 0xdb})
	header := func(tag uint32, value string) []byte {
		h := []byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0}
		h = binary.BigEndian.AppendUint32(h, 1)
		h = binary.BigEndian.AppendUint32(h, uint32(len(value)+1))
		h = binary.BigEndian.AppendUint32(h, tag)
		h = binary.BigEndian.AppendUint32(h, 6) // string
		h = binary.BigEndian.AppendUint32(h, 0)
		h = binary.BigEndian.AppendUint32(h, 1)
		return append(h, append([]byte(value), 0)...)
	}
	sig := header(62, "x") // 16 + 16 + 2 = 34 bytes, padded to 40
	for len(sig)%8 != 0 {
		sig = append(sig, 0)
	}
	out := append(lead, sig...)
	out = append(out, header(1125, "gzip")...)
	return append(out, compressWith(t, "gz", cpio)...)
}

func vint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

// rar5Block builds one RAR 5 block: CRC, size, then the fields.
func rar5Block(fields []byte) []byte {
	body := append(vint(uint64(len(fields))), fields...)
	crc := binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(body))
	return append(crc, body...)
}

// sampleRAR builds a RAR 5 archive with stored (uncompressed) files.
func sampleRAR() []byte {
	out := []byte("Rar!\x1a\x07\x01\x00")
	out = append(out, rar5Block(append(append(vint(1), vint(0)...), vint(0)...))...) // main header
	add := func(name string, content string, isDir bool) {
		var f []byte
		f = append(f, vint(2)...) // file header
		hflags := uint64(0)
		if !isDir {
			hflags = 0x2 // data area follows
		}
		f = append(f, vint(hflags)...)
		if !isDir {
			f = append(f, vint(uint64(len(content)))...) // data size
		}
		fileFlags := uint64(0x4) // CRC32 present
		if isDir {
			fileFlags = 0x1
		}
		f = append(f, vint(fileFlags)...)
		f = append(f, vint(uint64(len(content)))...) // unpacked size
		f = append(f, vint(0o644)...)                // attributes
		if !isDir {
			f = binary.LittleEndian.AppendUint32(f, crc32.ChecksumIEEE([]byte(content)))
		}
		f = append(f, vint(0)...) // compression: stored
		f = append(f, vint(1)...) // host OS: Unix
		f = append(f, vint(uint64(len(name)))...)
		f = append(f, name...)
		out = append(out, rar5Block(f)...)
		out = append(out, content...)
	}
	add("a.txt", "alpha", false)
	add("sub", "", true)
	add("sub/b.txt", "beta", false)
	out = append(out, rar5Block(append(append(vint(5), vint(0)...), vint(0)...))...) // end
	return out
}

func sampleISO(t *testing.T) []byte {
	t.Helper()
	w, err := iso9660.NewWriter()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Cleanup()
	for _, f := range sampleFiles {
		if err := w.AddFile(strings.NewReader(f.content), f.name); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := w.WriteTo(&buf, "SAMPLE"); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadOnlyFormats(t *testing.T) {
	cases := []struct {
		file   string
		format Format
		data   []byte
	}{
		{"s.7z", SevenZip, readFixture(t, "sample.7z")},
		{"s.rar", Rar, sampleRAR()},
		{"s.iso", ISO, sampleISO(t)},
		{"s.deb", Deb, sampleDeb(t)},
		{"s.rpm", RPM, sampleRPM(t)},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			if f, ok := Detect(c.file); !ok || f != c.format {
				t.Fatalf("Detect(%q) = %v, %v", c.file, f, ok)
			}
			if !c.format.ReadOnly() {
				t.Fatal("must be read only")
			}
			dir := t.TempDir()
			path := filepath.Join(dir, c.file)
			if err := os.WriteFile(path, c.data, 0o644); err != nil {
				t.Fatal(err)
			}
			local := vfs.NewLocal()

			afs, err := Mount(context.Background(), local, path, vfs.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer afs.Close()
			names := func(dir string) string {
				list, err := afs.List(dir)
				if err != nil {
					t.Fatal(err)
				}
				var out []string
				for _, e := range list {
					out = append(out, strings.ToLower(e.Name))
				}
				sort.Strings(out)
				return strings.Join(out, " ")
			}
			if got := names("/"); got != "a.txt sub" {
				t.Errorf("root = %q (links must stay hidden)", got)
			}
			if got := names("/sub"); got != "b.txt" {
				t.Errorf("sub = %q", got)
			}
			for _, f := range sampleFiles {
				target := "/" + f.name
				if c.format == ISO {
					// Plain ISO 9660 may store the names in upper case.
					target = findInsensitive(t, afs, f.name)
				}
				rc, err := afs.Open(target)
				if err != nil {
					t.Fatalf("Open(%s): %v", target, err)
				}
				got, _ := io.ReadAll(rc)
				rc.Close()
				if string(got) != f.content {
					t.Errorf("%s = %q, want %q", f.name, got, f.content)
				}
			}
			if _, err := afs.Create("/new.txt", 0o644); !errors.Is(err, ErrReadOnly) {
				t.Errorf("Create err = %v, want ErrReadOnly", err)
			}
			if err := afs.Mkdir("/d", 0o755); !errors.Is(err, ErrReadOnly) {
				t.Errorf("Mkdir err = %v", err)
			}
			if err := afs.Remove("/a.txt"); !errors.Is(err, ErrReadOnly) && c.format != ISO {
				t.Errorf("Remove err = %v", err)
			}

			// Unpacking works for every format.
			out := filepath.Join(dir, "out")
			res, err := Unpack(context.Background(), local, path, local, out, vfs.Options{})
			if err != nil {
				t.Fatal(err)
			}
			_ = res
			for _, f := range sampleFiles {
				b, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(f.name)))
				if err != nil {
					// ISO names may be upper case on disk.
					b, err = os.ReadFile(filepath.Join(out, strings.ToUpper(filepath.FromSlash(f.name))))
				}
				if err != nil || string(b) != f.content {
					t.Errorf("unpacked %s = %q, %v", f.name, b, err)
				}
			}
		})
	}
}

// findInsensitive returns the path of name in the archive, ignoring case.
func findInsensitive(t *testing.T, afs *FS, name string) string {
	t.Helper()
	cur := "/"
	for _, part := range strings.Split(name, "/") {
		list, err := afs.List(cur)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range list {
			if strings.EqualFold(e.Name, part) {
				cur = afs.Join(cur, e.Name)
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%q not found under %q", part, cur)
		}
	}
	return cur
}

func TestDetectAndStripExtNewFormats(t *testing.T) {
	for name, want := range map[string]string{
		"x.tar.bz2": "x", "x.TAR.XZ": "x", "x.tar.zst": "x", "x.7z": "x", "x.rar": "x",
		"x.iso": "x", "pkg_1.0_amd64.deb": "pkg_1.0_amd64", "x.rpm": "x", "x.tbz2": "x",
	} {
		if _, ok := Detect(name); !ok {
			t.Errorf("Detect(%q) = false", name)
		}
		if got := StripExt(name); got != want {
			t.Errorf("StripExt(%q) = %q, want %q", name, got, want)
		}
	}
	if _, ok := Detect("x.txt"); ok {
		t.Error("x.txt is no archive")
	}
}

func TestEncryptedOrBrokenArchivesGiveErrors(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"bad.7z", "bad.rar", "bad.iso", "bad.deb", "bad.rpm", "bad.tar.xz", "bad.tar.bz2", "bad.tar.zst"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("this is not an archive at all"), 0o644); err != nil {
			t.Fatal(err)
		}
		afs, err := Mount(context.Background(), vfs.NewLocal(), path, vfs.Options{})
		if err == nil {
			afs.Close()
			t.Errorf("%s: Mount must fail", name)
		}
	}
}

// The compressed tar formats can be changed: add a file and a directory,
// remove one, and read the result again.
func TestCompressedTarFormatsAreWritable(t *testing.T) {
	tarData := sampleTar(t)
	cases := []struct {
		file   string
		format Format
		data   []byte
	}{
		{"w.tar.bz2", TarBz2, readFixture(t, "sample.tar.bz2")},
		{"w.tar.xz", TarXz, compressWith(t, "xz", tarData)},
		{"w.tar.zst", TarZst, compressWith(t, "zst", tarData)},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			if c.format.ReadOnly() {
				t.Fatal("must be writable")
			}
			path := filepath.Join(t.TempDir(), c.file)
			if err := os.WriteFile(path, c.data, 0o644); err != nil {
				t.Fatal(err)
			}
			local := vfs.NewLocal()
			ctx := context.Background()
			afs, err := Mount(ctx, local, path, vfs.Options{})
			if err != nil {
				t.Fatal(err)
			}
			w, err := afs.Create("/new.txt", 0o644)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte("fresh"))
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := afs.Mkdir("/dir", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := afs.Remove("/a.txt"); err != nil {
				t.Fatal(err)
			}
			if err := afs.Flush(ctx, vfs.Options{}); err != nil {
				t.Fatal(err)
			}
			afs.Close()

			again, err := Mount(ctx, local, path, vfs.Options{})
			if err != nil {
				t.Fatalf("the rewritten archive cannot be read: %v", err)
			}
			defer again.Close()
			list, _ := again.List("/")
			var names []string
			for _, e := range list {
				names = append(names, e.Name)
			}
			sort.Strings(names)
			if got := strings.Join(names, " "); got != "dir new.txt sub" {
				t.Errorf("root = %q", got)
			}
			rc, err := again.Open("/new.txt")
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(rc)
			rc.Close()
			if string(got) != "fresh" {
				t.Errorf("new.txt = %q", got)
			}
		})
	}
}

// Pack makes archives in every writable format.
func TestPackWritesAllWritableFormats(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "f.txt"), []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := vfs.NewLocal()
	for _, f := range Formats {
		out := filepath.Join(t.TempDir(), "x"+f.Ext())
		if _, err := Pack(context.Background(), local, src, []string{"f.txt"}, local, out, f, vfs.Options{}); err != nil {
			t.Fatalf("%s: %v", f.Ext(), err)
		}
		afs, err := Mount(context.Background(), local, out, vfs.Options{})
		if err != nil {
			t.Fatalf("%s: %v", f.Ext(), err)
		}
		rc, err := afs.Open("/f.txt")
		if err != nil {
			t.Fatalf("%s: %v", f.Ext(), err)
		}
		got, _ := io.ReadAll(rc)
		rc.Close()
		afs.Close()
		if string(got) != "content" {
			t.Errorf("%s holds %q", f.Ext(), got)
		}
	}
}
