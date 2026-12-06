package i18n

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestKeysMatchBetweenLanguages(t *testing.T) {
	de, err := load(LangDE)
	if err != nil {
		t.Fatal(err)
	}
	en, err := load(LangEN)
	if err != nil {
		t.Fatal(err)
	}
	for k := range en {
		if _, ok := de[k]; !ok {
			t.Errorf("key %q missing in de.json", k)
		}
	}
	for k := range de {
		if _, ok := en[k]; !ok {
			t.Errorf("key %q missing in en.json", k)
		}
	}
}

func TestNoEszettInGerman(t *testing.T) {
	de, err := load(LangDE)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range de {
		for _, r := range v {
			if r == 'ß' {
				t.Errorf("key %q uses ß; Swiss spelling requires ss", k)
			}
		}
	}
}

func TestTranslate(t *testing.T) {
	tr, err := New(LangDE)
	if err != nil {
		t.Fatal(err)
	}
	if got := tr.T("button.cancel"); got != "Abbrechen" {
		t.Errorf("got %q, want Abbrechen", got)
	}
	if got := tr.T("status.marked", 2, "1 KB"); got != "2 markiert, 1 KB" {
		t.Errorf("got %q", got)
	}
	if got := tr.T("no.such.key"); got != "no.such.key" {
		t.Errorf("missing key should be returned as is, got %q", got)
	}
}

func TestUnknownLanguageFallsBackToEnglish(t *testing.T) {
	tr, err := New("es")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Lang() != LangEN {
		t.Errorf("got %q, want en", tr.Lang())
	}
}

func TestResolve(t *testing.T) {
	german := func(string) string { return "de_CH.UTF-8" }
	english := func(string) string { return "en_US.UTF-8" }
	if got := Resolve("auto", german); got != LangDE {
		t.Errorf("auto with a German locale: got %q", got)
	}
	if got := Resolve("en", german); got != LangEN {
		t.Errorf("explicit en must win over the locale: got %q", got)
	}
	if got := Resolve("de", english); got != LangDE {
		t.Errorf("explicit de must win over the locale: got %q", got)
	}
	if got := Resolve("", english); got != LangEN {
		t.Errorf("empty setting behaves like auto: got %q", got)
	}
}

func TestDetectLang(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"LANG": "de_CH.UTF-8"}, LangDE},
		{map[string]string{"LANG": "en_US.UTF-8"}, LangEN},
		{map[string]string{"LANG": "es_ES.UTF-8"}, LangEN},
		{map[string]string{"LC_ALL": "de_DE.UTF-8", "LANG": "en_US.UTF-8"}, LangDE},
		{map[string]string{"LANG": "C"}, LangEN},
		{map[string]string{}, LangEN},
	}
	for _, c := range cases {
		got := DetectLang(func(k string) string { return c.env[k] })
		if got != c.want {
			t.Errorf("%v: got %q, want %q", c.env, got, c.want)
		}
	}
}

func TestAllLanguagesHaveTheSameKeysAndPlaceholders(t *testing.T) {
	en, err := load(LangEN)
	if err != nil {
		t.Fatal(err)
	}
	verb := regexp.MustCompile(`%[-+# 0]*\d*[a-z%]`)
	for _, lang := range Languages {
		m, err := load(lang)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range en {
			got, ok := m[k]
			if !ok {
				t.Errorf("%s: key %q is missing", lang, k)
				continue
			}
			if !reflect.DeepEqual(verb.FindAllString(v, -1), verb.FindAllString(got, -1)) {
				t.Errorf("%s: key %q has other placeholders than English: %q vs %q", lang, k, got, v)
			}
			if strings.TrimSpace(got) == "" {
				t.Errorf("%s: key %q is empty", lang, k)
			}
		}
		for k := range m {
			if _, ok := en[k]; !ok {
				t.Errorf("%s: key %q does not exist in English", lang, k)
			}
		}
	}
}

func TestDetectsFrenchAndItalian(t *testing.T) {
	for env, want := range map[string]string{"fr_CH.UTF-8": LangFR, "it_IT.UTF-8": LangIT, "de_CH.UTF-8": LangDE} {
		got := DetectLang(func(k string) string {
			if k == "LANG" {
				return env
			}
			return ""
		})
		if got != want {
			t.Errorf("LANG=%s: got %q, want %q", env, got, want)
		}
	}
	for _, l := range Languages {
		if got := Resolve(l, func(string) string { return "" }); got != l {
			t.Errorf("Resolve(%q) = %q", l, got)
		}
	}
}
