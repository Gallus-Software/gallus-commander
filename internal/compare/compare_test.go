package compare

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"guisan/internal/vfs"
)

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func file(name string, size int64, age time.Duration) vfs.Entry {
	return vfs.Entry{Name: name, Size: size, ModTime: t0.Add(age)}
}

func dir(name string) vfs.Entry { return vfs.Entry{Name: name, IsDir: true, ModTime: t0} }

func TestDirs(t *testing.T) {
	left := []vfs.Entry{
		file("only-left", 1, 0),
		file("same", 5, 0),
		file("same-within-tolerance", 5, 0),
		file("newer-left", 5, time.Hour),
		file("newer-right", 5, 0),
		file("size-differs", 5, 0),
		dir("both-dirs"),
		dir("dir-vs-file"),
	}
	right := []vfs.Entry{
		file("only-right", 1, 0),
		file("same", 5, 0),
		file("same-within-tolerance", 5, time.Second),
		file("newer-left", 5, 0),
		file("newer-right", 5, time.Hour),
		file("size-differs", 9, 0),
		dir("both-dirs"),
		file("dir-vs-file", 1, 0),
	}
	got := Dirs(left, right)
	wantL := []string{"only-left", "newer-left", "size-differs", "dir-vs-file"}
	wantR := []string{"size-differs", "dir-vs-file", "newer-right", "only-right"}
	// The order inside a side follows the listings; compare as sets.
	if !sameSet(got.Left, wantL) || !sameSet(got.Right, wantR) {
		t.Errorf("Dirs = %+v\nwant left %v right %v", got, wantL, wantR)
	}
}

func TestEqualDirectoriesMarkNothing(t *testing.T) {
	a := []vfs.Entry{file("x", 1, 0), dir("d")}
	if got := Dirs(a, a); len(got.Left)+len(got.Right) != 0 {
		t.Errorf("Dirs = %+v, want nothing", got)
	}
	if got := Dirs(nil, nil); !reflect.DeepEqual(got, Result{}) {
		t.Errorf("Dirs(nil, nil) = %+v", got)
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]int{}
	for _, s := range a {
		m[s]++
	}
	for _, s := range b {
		m[s]--
	}
	for _, n := range m {
		if n != 0 {
			return false
		}
	}
	return true
}

func TestCompareMethods(t *testing.T) {
	left := []vfs.Entry{
		file("time", 5, time.Hour),
		file("size", 5, 0),
		file("content", 5, time.Hour),
		file("alike", 5, 0),
	}
	right := []vfs.Entry{
		file("time", 5, 0),
		file("size", 9, 0),
		file("content", 5, 0),
		file("alike", 5, 0),
	}
	// Size only ignores the time.
	res, err := Compare(left, right, SizeOnly, nil)
	if err != nil || !reflect.DeepEqual(res, Result{Left: []string{"size"}, Right: []string{"size"}}) {
		t.Errorf("size only = %+v, %v", res, err)
	}
	// Thorough looks at the content of files with equal size and time-alike
	// files only when the content differs.
	differs := map[string]bool{"content": true}
	res, err = Compare(left, right, Thorough, func(n string) (bool, error) { return !differs[n], nil })
	if err != nil {
		t.Fatal(err)
	}
	// "size" differs by size (both sides), "content" differs by content and is
	// newer on the left; "time" has equal content, so the times do not matter.
	if !slicesEqual(res.Left, []string{"size", "content"}) || !slicesEqual(res.Right, []string{"size"}) {
		t.Errorf("thorough = %+v", res)
	}
	// An error from the content check stops the comparison.
	if _, err := Compare(left, right, Thorough, func(string) (bool, error) { return false, errors.New("boom") }); err == nil {
		t.Error("the error was swallowed")
	}
}

func slicesEqual(a, b []string) bool { return reflect.DeepEqual(a, b) }

func TestEqual(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 200000)
	other := append(bytes.Clone(big), 'y')
	cases := []struct {
		a, b []byte
		want bool
	}{
		{nil, nil, true},
		{big, big, true},
		{big, other, false},
		{[]byte("abc"), []byte("abd"), false},
	}
	for i, c := range cases {
		got, err := Equal(context.Background(), bytes.NewReader(c.a), bytes.NewReader(c.b))
		if err != nil || got != c.want {
			t.Errorf("case %d = %v, %v; want %v", i, got, err, c.want)
		}
	}
}
