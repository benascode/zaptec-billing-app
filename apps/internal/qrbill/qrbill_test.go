package qrbill

import (
	"strings"
	"testing"
)

// Example data from the SIX implementation guidelines.
func example() Bill {
	return Bill{
		IBAN:      "CH44 3199 9123 0008 8901 2",
		Creditor:  Address{Name: "Robert Schneider AG", Street: "Rue du Lac", BuildingNumber: "1268", PostCode: "2501", Town: "Biel", Country: "CH"},
		Amount:    199595,
		Currency:  "CHF",
		Debtor:    &Address{Name: "Pia-Maria Rutschmann-Schnyder", Street: "Grosse Marktgasse", BuildingNumber: "28", PostCode: "9400", Town: "Rorschach", Country: "CH"},
		Reference: "21 00000 00003 13947 14300 09017",
		Message:   "Auftrag vom 15.06.2020",
	}
}

func TestPayload(t *testing.T) {
	p, err := example().Payload()
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"SPC", "0200", "1", "CH4431999123000889012",
		"S", "Robert Schneider AG", "Rue du Lac", "1268", "2501", "Biel", "CH",
		"", "", "", "", "", "", "",
		"1995.95", "CHF",
		"S", "Pia-Maria Rutschmann-Schnyder", "Grosse Marktgasse", "28", "9400", "Rorschach", "CH",
		"QRR", "210000000003139471430009017", "Auftrag vom 15.06.2020", "EPD",
	}, "\n")
	if p != want {
		t.Errorf("payload:\n%s\nwant:\n%s", p, want)
	}
}

func TestValidate(t *testing.T) {
	tests := map[string]func(*Bill){
		"not a QR-IBAN":       func(b *Bill) { b.IBAN = "CH93 0076 2011 6238 5295 7" },
		"wrong IBAN checksum": func(b *Bill) { b.IBAN = "CH45 3199 9123 0008 8901 2" },
		"wrong check digit":   func(b *Bill) { b.Reference = "21 00000 00003 13947 14300 09018" },
		"short reference":     func(b *Bill) { b.Reference = "123" },
		"missing town":        func(b *Bill) { b.Creditor.Town = "" },
		"lowercase country":   func(b *Bill) { b.Debtor.Country = "ch" },
		"line break":          func(b *Bill) { b.Debtor.Name = "a\nb" },
		"message line break":  func(b *Bill) { b.Message = "a\nb" },
		"emoji":               func(b *Bill) { b.Creditor.Name = "Robert 🚗" },
		"numeric country":     func(b *Bill) { b.Creditor.Country = "12" },
		"letters in IID":      func(b *Bill) { b.IBAN = "CH44 3A99 9123 0008 8901 2" },
		"currency":            func(b *Bill) { b.Currency = "USD" },
		"long message":        func(b *Bill) { b.Message = strings.Repeat("x", 141) },
	}
	if err := example().Validate(); err != nil {
		t.Fatalf("example invalid: %v", err)
	}
	ok := example()
	ok.Debtor = &Address{Name: "Zoë Müller-Çelik Ștefan", Street: "Rue de l'Église", PostCode: "1700", Town: "Fribourg", Country: "CH"}
	if err := ok.Validate(); err != nil {
		t.Errorf("accented names rejected: %v", err)
	}
	for name, mutate := range tests {
		b := example()
		d := *b.Debtor
		b.Debtor = &d
		mutate(&b)
		if err := b.Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestCheckDigit(t *testing.T) {
	if got := CheckDigit("21000000000313947143000901"); got != '7' {
		t.Errorf("CheckDigit = %c, want 7", got)
	}
}

func TestFormatting(t *testing.T) {
	if got := FormatIBAN("CH4431999123000889012"); got != "CH44 3199 9123 0008 8901 2" {
		t.Errorf("FormatIBAN = %q", got)
	}
	if got := FormatQRReference("210000000003139471430009017"); got != "21 00000 00003 13947 14300 09017" {
		t.Errorf("FormatQRReference = %q", got)
	}
	if got := FormatAmount(199595); got != "1 995.95" {
		t.Errorf("FormatAmount = %q", got)
	}
	a := Address{Name: "N", Street: "Rue", BuildingNumber: "1", PostCode: "75001", Town: "Paris", Country: "FR"}
	if got := strings.Join(a.PrintLines(), "|"); got != "N|Rue 1|FR-75001 Paris" {
		t.Errorf("PrintLines = %q", got)
	}
}
