package archive

import (
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	bzip2w "github.com/dsnet/compress/bzip2"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// ReadOnly reports whether archives of the format can be read but not changed.
func (f Format) ReadOnly() bool {
	switch f {
	case Zip, Tar, TarGz, TarBz2, TarXz, TarZst:
		return false
	}
	return true
}

// compressWriter wraps out in the compression of a tar family format. The
// returned function finishes the compression; it does not close out.
func compressWriter(format Format, out io.Writer) (io.Writer, func() error, error) {
	switch format {
	case TarGz:
		gz := gzip.NewWriter(out)
		return gz, gz.Close, nil
	case TarBz2:
		bz, err := bzip2w.NewWriter(out, &bzip2w.WriterConfig{Level: bzip2w.DefaultCompression})
		if err != nil {
			return nil, nil, fmt.Errorf("bzip2: %w", err)
		}
		return bz, bz.Close, nil
	case TarXz:
		xw, err := xz.NewWriter(out)
		if err != nil {
			return nil, nil, fmt.Errorf("xz: %w", err)
		}
		return xw, xw.Close, nil
	case TarZst:
		zw, err := zstd.NewWriter(out)
		if err != nil {
			return nil, nil, fmt.Errorf("zstd: %w", err)
		}
		return zw, zw.Close, nil
	}
	return out, func() error { return nil }, nil
}

// tarFamily reports whether the format is a tar stream, possibly compressed or
// wrapped (a deb package holds a compressed tar stream).
func (f Format) tarFamily() bool {
	switch f {
	case Tar, TarGz, TarBz2, TarXz, TarZst, Deb:
		return true
	}
	return false
}

// ReadsThrough reports whether opening an archive of the format means reading
// all of it once (and keeping a temporary copy), which can take a while for
// large files.
func (f Format) ReadsThrough() bool {
	switch f {
	case Zip, SevenZip, ISO:
		return false
	}
	return true
}

// ErrReadOnly is returned for changes to an archive format that is read only.
var ErrReadOnly = errors.New("this archive format is read only")

// ErrEncrypted is returned for archives whose content is encrypted.
var ErrEncrypted = errors.New("encrypted archives are not supported")

// decompressor returns a reader for data compressed by the named method, and
// a function that releases it.
func decompressor(method string, r io.Reader) (io.Reader, func(), error) {
	none := func() {}
	switch method {
	case "", "none", "tar":
		return r, none, nil
	case "gz", "gzip":
		zr, err := gzip.NewReader(r)
		if err != nil {
			return nil, none, fmt.Errorf("gzip: %w", err)
		}
		return zr, func() { _ = zr.Close() }, nil
	case "bz2", "bzip2":
		return bzip2.NewReader(r), none, nil
	case "xz":
		xr, err := xz.NewReader(r)
		if err != nil {
			return nil, none, fmt.Errorf("xz: %w", err)
		}
		return xr, none, nil
	case "lzma":
		lr, err := lzma.NewReader(r)
		if err != nil {
			return nil, none, fmt.Errorf("lzma: %w", err)
		}
		return lr, none, nil
	case "zst", "zstd":
		zr, err := zstd.NewReader(r)
		if err != nil {
			return nil, none, fmt.Errorf("zstd: %w", err)
		}
		return zr, zr.Close, nil
	}
	return nil, none, fmt.Errorf("unknown compression %q", method)
}

// tarStream returns the plain tar stream inside an archive file of a tar
// family format.
func tarStream(format Format, r io.Reader) (io.Reader, func(), error) {
	switch format {
	case Tar:
		return r, func() {}, nil
	case TarGz:
		return decompressor("gz", r)
	case TarBz2:
		return decompressor("bz2", r)
	case TarXz:
		return decompressor("xz", r)
	case TarZst:
		return decompressor("zst", r)
	case Deb:
		member, name, err := debDataMember(r)
		if err != nil {
			return nil, func() {}, err
		}
		method := ""
		if i := strings.LastIndex(name, "."); i >= 0 && strings.HasPrefix(name, "data.tar.") {
			method = name[i+1:]
		}
		return decompressor(method, member)
	}
	return nil, func() {}, fmt.Errorf("not a tar format")
}

// debDataMember finds the data.tar member in the ar container of a deb package.
func debDataMember(r io.Reader) (io.Reader, string, error) {
	magic := make([]byte, 8)
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != "!<arch>\n" {
		return nil, "", errors.New("not a deb package")
	}
	for {
		hdr := make([]byte, 60)
		if _, err := io.ReadFull(r, hdr); err != nil {
			return nil, "", errors.New("deb package without data.tar")
		}
		name := strings.TrimRight(strings.TrimSpace(string(hdr[:16])), "/")
		size, err := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
		if err != nil || size < 0 {
			return nil, "", errors.New("damaged deb package")
		}
		if strings.HasPrefix(name, "data.tar") {
			return io.LimitReader(r, size), name, nil
		}
		if _, err := io.CopyN(io.Discard, r, size+size%2); err != nil {
			return nil, "", errors.New("deb package without data.tar")
		}
	}
}

// rpmPayload returns the uncompressed cpio stream of an rpm package.
func rpmPayload(r io.Reader) (io.Reader, func(), error) {
	br := bufio.NewReader(r)
	lead := make([]byte, 96)
	if _, err := io.ReadFull(br, lead); err != nil || lead[0] != 0xed || lead[1] != 0xab || lead[2] != 0xee || lead[3] != 0xdb {
		return nil, func() {}, errors.New("not an rpm package")
	}
	if _, _, err := rpmHeader(br, true); err != nil {
		return nil, func() {}, err
	}
	tags, data, err := rpmHeader(br, false)
	if err != nil {
		return nil, func() {}, err
	}
	method := "gzip"
	if off, ok := tags[1125]; ok && off >= 0 && off < len(data) { // PAYLOADCOMPRESSOR
		end := off
		for end < len(data) && data[end] != 0 {
			end++
		}
		method = string(data[off:end])
	}
	if format, ok := tags[1124]; ok && format >= 0 && format < len(data) { // PAYLOADFORMAT
		if !strings.HasPrefix(string(data[format:]), "cpio") {
			return nil, func() {}, errors.New("unsupported rpm payload format")
		}
	}
	return decompressor(method, br)
}

// rpmHeader reads one header structure. For the signature header the padding
// to eight bytes is skipped. It returns the data offset of each tag.
func rpmHeader(r io.Reader, signature bool) (map[int]int, []byte, error) {
	head := make([]byte, 16)
	if _, err := io.ReadFull(r, head); err != nil || head[0] != 0x8e || head[1] != 0xad || head[2] != 0xe8 {
		return nil, nil, errors.New("damaged rpm header")
	}
	n := int(binary.BigEndian.Uint32(head[8:12]))
	size := int(binary.BigEndian.Uint32(head[12:16]))
	if n < 0 || n > 1<<16 || size < 0 || size > 1<<28 {
		return nil, nil, errors.New("damaged rpm header")
	}
	index := make([]byte, n*16)
	if _, err := io.ReadFull(r, index); err != nil {
		return nil, nil, errors.New("damaged rpm header")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, nil, errors.New("damaged rpm header")
	}
	if signature {
		if pad := (8 - (16+n*16+size)%8) % 8; pad > 0 {
			if _, err := io.CopyN(io.Discard, r, int64(pad)); err != nil {
				return nil, nil, errors.New("damaged rpm header")
			}
		}
	}
	tags := make(map[int]int, n)
	for i := 0; i < n; i++ {
		e := index[i*16 : i*16+16]
		tags[int(binary.BigEndian.Uint32(e[0:4]))] = int(binary.BigEndian.Uint32(e[8:12]))
	}
	return tags, data, nil
}
