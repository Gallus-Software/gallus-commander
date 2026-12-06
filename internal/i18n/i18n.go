// Package i18n provides the translated user texts. The texts live in JSON
// files that are embedded into the binary.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed de.json en.json fr.json it.json
var files embed.FS

// Supported languages. English is the fallback.
const (
	LangDE = "de"
	LangEN = "en"
	LangFR = "fr"
	LangIT = "it"
)

// Languages lists the supported language codes.
var Languages = []string{LangDE, LangEN, LangFR, LangIT}

func supported(lang string) bool {
	for _, l := range Languages {
		if l == lang {
			return true
		}
	}
	return false
}

// Translator returns texts for one language.
type Translator struct {
	lang     string
	messages map[string]string
	fallback map[string]string
}

// New creates a translator. Unknown languages fall back to English.
func New(lang string) (*Translator, error) {
	if !supported(lang) {
		lang = LangEN
	}
	fallback, err := load(LangEN)
	if err != nil {
		return nil, err
	}
	messages := fallback
	if lang != LangEN {
		if messages, err = load(lang); err != nil {
			return nil, err
		}
	}
	return &Translator{lang: lang, messages: messages, fallback: fallback}, nil
}

// Lang returns the active language code.
func (t *Translator) Lang() string { return t.lang }

// T returns the text for key, formatted with args. A key missing in the
// active language falls back to English; a key missing everywhere is returned
// as is, so that the gap is visible.
func (t *Translator) T(key string, args ...any) string {
	msg, ok := t.messages[key]
	if !ok {
		if msg, ok = t.fallback[key]; !ok {
			return key
		}
	}
	if len(args) == 0 {
		return msg
	}
	return fmt.Sprintf(msg, args...)
}

// Resolve turns the language setting ("auto" or a language code) into a language
// code. "auto" is detected from the locale variables.
func Resolve(setting string, getenv func(string) string) string {
	if supported(setting) {
		return setting
	}
	return DetectLang(getenv)
}

// DetectLang picks the language from the locale variables LC_ALL,
// LC_MESSAGES and LANG (in this order of priority).
func DetectLang(getenv func(string) string) string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.ToLower(getenv(name))
		if v == "" || v == "c" || v == "posix" {
			continue
		}
		for _, l := range Languages {
			if strings.HasPrefix(v, l) {
				return l
			}
		}
		return LangEN
	}
	return LangEN
}

func load(lang string) (map[string]string, error) {
	data, err := files.ReadFile(lang + ".json")
	if err != nil {
		return nil, fmt.Errorf("read translations %q: %w", lang, err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse translations %q: %w", lang, err)
	}
	return m, nil
}
