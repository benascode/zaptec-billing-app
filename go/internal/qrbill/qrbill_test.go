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
	if got := FormatReference("210000000003139471430009017"); got != "21 00000 00003 13947 14300 09017" {
		t.Errorf("FormatReference(QRR) = %q", got)
	}
	if got := FormatReference("RF18539007547034"); got != "RF18 5390 0754 7034" {
		t.Errorf("FormatReference(SCOR) = %q", got)
	}
	if got := FormatAmount(199595); got != "1 995.95" {
		t.Errorf("FormatAmount = %q", got)
	}
	a := Address{Name: "N", Street: "Rue", BuildingNumber: "1", PostCode: "75001", Town: "Paris", Country: "FR"}
	if got := strings.Join(a.PrintLines(), "|"); got != "N|Rue 1|FR-75001 Paris" {
		t.Errorf("PrintLines = %q", got)
	}
}

func TestReferenceTypes(t *testing.T) {
	// SIX example with an IBAN (not a QR-IBAN) and a creditor reference.
	b := example()
	b.IBAN, b.Reference = "CH58 0079 1123 0008 8901 2", "RF18 5390 0754 7034"
	if rt, err := b.RefType(); err != nil || rt != RefCreditor {
		t.Errorf("SCOR: %s, %v", rt, err)
	}
	p, err := b.Payload()
	if err != nil || !strings.Contains(p, "\nSCOR\nRF18539007547034\n") {
		t.Errorf("SCOR payload %q, %v", p, err)
	}
	b.Reference = ""
	if rt, err := b.RefType(); err != nil || rt != RefNone {
		t.Errorf("NON: %s, %v", rt, err)
	}
	for ref, ok := range map[string]bool{"RF19539007547034": false, "RF18 5390 0754 7034": true, "RF1": false, "RF18!": false,
		"210000000003139471430009017": false} {
		b.Reference = ref
		if _, err := b.RefType(); (err == nil) != ok {
			t.Errorf("IBAN with %q: %v", ref, err)
		}
	}
	// A QR-IBAN needs a QR reference.
	b = example()
	b.Reference = "RF18539007547034"
	if _, err := b.RefType(); err == nil {
		t.Error("QR-IBAN with a creditor reference: no error")
	}
}

func TestBuildReferences(t *testing.T) {
	r, err := CreditorReference("539007547034")
	if err != nil || r != "RF18539007547034" {
		t.Errorf("CreditorReference = %q, %v", r, err)
	}
	if _, err := CreditorReference("1234567890123456789012"); err == nil {
		t.Error("22 characters: no error")
	}
	q, err := QRReference("21000000000313947143000901")
	if err != nil || q != "210000000003139471430009017" {
		t.Errorf("QRReference = %q, %v", q, err)
	}
	for _, bad := range []string{"123", "2100000000031394714300090x"} {
		if _, err := QRReference(bad); err == nil {
			t.Errorf("QRReference(%q): no error", bad)
		}
	}
}

func TestValidateIBAN(t *testing.T) {
	for iban, ok := range map[string]bool{
		"CH5604835012345678009": true,
		"CH840483501234567801A": true,  // letters are allowed in the account number
		"CH410A835012345678009": false, // but not in the institution ID
		"DE5604835012345678009": false,
	} {
		if err := validateIBAN(iban); (err == nil) != ok {
			t.Errorf("%s: %v", iban, err)
		}
	}
}
