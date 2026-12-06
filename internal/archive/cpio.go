package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"time"
)

// seqEntry describes one entry of a stream that can only be read in order.
type seqEntry struct {
	name    string
	isDir   bool
	regular bool
	mode    fs.FileMode
	mod     time.Time
}

// cpioReader reads a "newc" cpio stream, the payload format of rpm packages.
type cpioReader struct {
	r    io.Reader
	data *io.LimitedReader
	pad  int64
}

func hexField(b []byte) (int64, error) { return strconv.ParseInt(string(b), 16, 64) }

// next skips what is left of the previous entry and reads the next header.
// It returns io.EOF at the end of the archive.
func (c *cpioReader) next() (seqEntry, io.Reader, error) {
	if c.data != nil {
		if _, err := io.CopyN(io.Discard, c.r, c.data.N+c.pad); err != nil {
			return seqEntry{}, nil, fmt.Errorf("skip cpio data: %w", err)
		}
		c.data = nil
	}
	h := make([]byte, 110)
	if _, err := io.ReadFull(c.r, h); err != nil {
		return seqEntry{}, nil, fmt.Errorf("read cpio header: %w", err)
	}
	if s := string(h[:6]); s != "070701" && s != "070702" {
		return seqEntry{}, nil, errors.New("unsupported cpio format")
	}
	var f [13]int64
	for i := range f {
		v, err := hexField(h[6+i*8 : 14+i*8])
		if err != nil {
			return seqEntry{}, nil, errors.New("damaged cpio header")
		}
		f[i] = v
	}
	mode, mtime, size, nameLen := f[1], f[5], f[6], f[11]
	if nameLen < 1 || nameLen > 4096 || size < 0 {
		return seqEntry{}, nil, errors.New("damaged cpio header")
	}
	name := make([]byte, nameLen)
	if _, err := io.ReadFull(c.r, name); err != nil {
		return seqEntry{}, nil, fmt.Errorf("read cpio name: %w", err)
	}
	if skip := (4 - (110+nameLen)%4) % 4; skip > 0 {
		if _, err := io.CopyN(io.Discard, c.r, skip); err != nil {
			return seqEntry{}, nil, fmt.Errorf("read cpio name: %w", err)
		}
	}
	n := strings.TrimRight(string(name), "\x00")
	if n == "TRAILER!!!" {
		return seqEntry{}, nil, io.EOF
	}
	e := seqEntry{name: n, mod: time.Unix(mtime, 0), mode: fs.FileMode(mode & 0o777)}
	switch mode & 0o170000 {
	case 0o040000:
		e.isDir, e.mode = true, e.mode|fs.ModeDir
	case 0o100000:
		e.regular = true
	}
	c.data = &io.LimitedReader{R: c.r, N: size}
	c.pad = (4 - size%4) % 4
	return e, c.data, nil
}
