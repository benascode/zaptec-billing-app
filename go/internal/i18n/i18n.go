// Package i18n holds the texts of invoices, reports and mails in German,
// French, Italian and English (locales/*.json, embedded). The labels of
// the QR-bill payment part are the ones the SIX style guide prescribes.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"
)

//go:embed locales/*.json
var files embed.FS

// Default is the language used when none is configured.
const Default = "de"

// Languages lists the supported language codes.
var Languages = []string{"de", "fr", "it", "en"}

var texts = func() map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, lang := range Languages {
		data, err := files.ReadFile("locales/" + lang + ".json")
		if err != nil {
			panic(err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(data, &m); err != nil {
			panic(fmt.Sprintf("locales/%s.json: %v", lang, err))
		}
		out[lang] = m
	}
	return out
}()

// T gives the texts of one language. The zero value is German.
type T struct{ lang string }

// For returns the texts of lang (de, fr, it or en).
func For(lang string) (T, error) {
	if !slices.Contains(Languages, lang) {
		return T{}, fmt.Errorf("language %q: want one of %v", lang, Languages)
	}
	return T{lang}, nil
}

// Lang returns the language code.
func (t T) Lang() string {
	if t.lang == "" {
		return Default
	}
	return t.lang
}

// S returns the text of key; a missing key (caught by the tests) is
// returned as is.
func (t T) S(key string) string {
	if s, ok := texts[t.Lang()][key]; ok {
		return s
	}
	return key
}

// F formats the text of key with args.
func (t T) F(key string, args ...any) string { return fmt.Sprintf(t.S(key), args...) }

// Month returns the name of a month and its year, e.g. "März 2027".
func (t T) Month(year int, m time.Month) string {
	return t.S("month."+strconv.Itoa(int(m))) + " " + strconv.Itoa(year)
}
