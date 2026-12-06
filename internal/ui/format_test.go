package ui

import "testing"

func TestHumanSize(t *testing.T) {
	cases := map[int64]string{
		0:                      "0",
		1023:                   "1023",
		1024:                   "1.0K",
		1536:                   "1.5K",
		1024 * 1024:            "1.0M",
		5 * 1024 * 1024 * 1024: "5.0G",
	}
	for in, want := range cases {
		if got := humanSize(in); got != want {
			t.Errorf("humanSize(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchPattern(t *testing.T) {
	ok, err := matchPattern("*.txt", "a.txt")
	if err != nil || !ok {
		t.Errorf("*.txt should match a.txt (ok=%v err=%v)", ok, err)
	}
	ok, err = matchPattern("*.txt", "a.go")
	if err != nil || ok {
		t.Errorf("*.txt should not match a.go (ok=%v err=%v)", ok, err)
	}
	if _, err = matchPattern("[", "a"); err == nil {
		t.Error("expected an error for a malformed pattern")
	}
}

func TestShorten(t *testing.T) {
	if got := shorten("short", 10); got != "short" {
		t.Errorf("got %q", got)
	}
	if got := shorten("/very/long/path/name.txt", 10); got != "…/name.txt" {
		t.Errorf("got %q", got)
	}
	if got := shorten("äöüäöüäöüäöü", 5); len([]rune(got)) != 5 || []rune(got)[0] != '…' {
		t.Errorf("got %q, want 5 runes starting with an ellipsis", got)
	}
}

func TestProgressBar(t *testing.T) {
	if got := progressBar(0, 4); got != "░░░░" {
		t.Errorf("got %q", got)
	}
	if got := progressBar(0.5, 4); got != "██░░" {
		t.Errorf("got %q", got)
	}
	if got := progressBar(2, 4); got != "████" {
		t.Errorf("over 100%% should be clamped, got %q", got)
	}
	if got := progressBar(-1, 4); got != "░░░░" {
		t.Errorf("negative should be clamped, got %q", got)
	}
}
