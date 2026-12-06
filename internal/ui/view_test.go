package ui

import (
	"errors"
	"strings"
	"testing"
)

func TestViewTextPlain(t *testing.T) {
	text, binary := viewText([]byte("hello\nwörld\n"))
	if binary || text != "hello\nwörld\n" {
		t.Errorf("got %q binary=%v", text, binary)
	}
}

func TestViewTextCutInsideCharacter(t *testing.T) {
	// "ö" is two bytes; cutting after the first byte must not make it binary.
	data := []byte("abc")
	data = append(data, []byte("ö")[0])
	text, binary := viewText(data)
	if binary || text != "abc" {
		t.Errorf("got %q binary=%v", text, binary)
	}
}

func TestViewTextBinary(t *testing.T) {
	text, binary := viewText([]byte{0x7f, 'E', 'L', 'F', 0, 1, 2, 3})
	if !binary {
		t.Fatal("data with a NUL byte should be shown as hex")
	}
	if !strings.Contains(text, "7f 45 4c 46") {
		t.Errorf("hex dump missing: %q", text)
	}
}

func TestEditorCommand(t *testing.T) {
	has := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, h := range names {
				if h == n {
					return "/bin/" + n, nil
				}
			}
			return "", errors.New("not found")
		}
	}
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "EDITOR" {
				return v
			}
			return ""
		}
	}

	cases := []struct {
		name    string
		setting string
		editor  string // $EDITOR
		have    []string
		want    string
		err     error
	}{
		{"explicit command", "micro", "", []string{"micro"}, "micro", nil},
		{"explicit command with arguments", "nano -w", "", []string{"nano"}, "nano -w", nil},
		{"explicit command ignores $EDITOR", "micro", "joe", []string{"micro", "joe"}, "micro", nil},
		{"explicit command is not replaced by a fallback", "micro", "", []string{"joe", "nano", "vi"}, "", ErrNoEditor},
		{"auto prefers $EDITOR", "auto", "micro", []string{"micro", "joe"}, "micro", nil},
		{"auto with arguments in $EDITOR", "auto", "code -w", []string{"code"}, "code -w", nil},
		{"auto falls back to joe", "auto", "missing", []string{"joe", "nano", "vi"}, "joe", nil},
		{"auto then nano", "auto", "", []string{"nano", "vi"}, "nano", nil},
		{"auto then vi", "auto", "", []string{"vi"}, "vi", nil},
		{"auto with nothing installed", "auto", "", nil, "", ErrNoEditor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := editorCommand(c.setting, env(c.editor), has(c.have...))
			if !errors.Is(err, c.err) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("got %q, want %q", strings.Join(got, " "), c.want)
			}
		})
	}
}

func TestEditorCommandErrorNamesTheMissingProgram(t *testing.T) {
	_, err := editorCommand("micro -x", func(string) string { return "" },
		func(string) (string, error) { return "", errors.New("not found") })
	if err == nil || !strings.Contains(err.Error(), "micro") {
		t.Errorf("error should name the program, got %v", err)
	}
}

func TestViewTextLatin1IsNotBinary(t *testing.T) {
	text, binary := viewText([]byte("caf\xe9\n"))
	if binary || text != "café\n" {
		t.Errorf("got %q binary=%v, want the text read as Latin-1", text, binary)
	}
}

func TestDecodeTextNormalisesLineEnds(t *testing.T) {
	if got := decodeText([]byte("a\r\nb\r\n"), encUTF8); got != "a\nb\n" {
		t.Errorf("got %q", got)
	}
}
