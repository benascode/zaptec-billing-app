package i18n

import (
	"regexp"
	"slices"
	"testing"
	"time"
)

var verbs = regexp.MustCompile(`%[%a-z]`)

// Every language has the keys of German, with the same format verbs in
// the same order.
func TestLanguagesComplete(t *testing.T) {
	de := texts[Default]
	for _, lang := range Languages {
		m := texts[lang]
		if len(m) != len(de) {
			t.Errorf("%s has %d texts, de %d", lang, len(m), len(de))
		}
		for k, v := range de {
			got, ok := m[k]
			switch {
			case !ok:
				t.Errorf("%s: %s missing", lang, k)
			case got == "":
				t.Errorf("%s: %s empty", lang, k)
			case !slices.Equal(verbs.FindAllString(got, -1), verbs.FindAllString(v, -1)):
				t.Errorf("%s: %s has verbs %q, de %q", lang, k, verbs.FindAllString(got, -1), verbs.FindAllString(v, -1))
			}
		}
	}
}

func TestFor(t *testing.T) {
	fr, err := For("fr")
	if err != nil || fr.Month(2027, time.March) != "mars 2027" || fr.F("invoice.title", "x") != "Facture x" {
		t.Errorf("fr: %v", err)
	}
	if _, err := For("rm"); err == nil {
		t.Error("unknown language: no error")
	}
	var zero T
	if zero.Lang() != "de" || zero.S("qr.payment_part") != "Zahlteil" || zero.S("nope") != "nope" {
		t.Error("zero value is not German")
	}
}
