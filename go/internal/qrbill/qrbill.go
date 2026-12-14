// Package qrbill builds the data of a Swiss QR-bill (Swiss Payment
// Standards, Swiss Implementation Guidelines for the QR-bill, version 2.3):
// validation of IBAN and reference (QR reference with a QR-IBAN, creditor
// reference ISO 11649 or none with an IBAN), the QR code payload and the
// formatting rules for the printed payment part. Only structured addresses
// (type S) are supported; combined addresses are no longer allowed since
// November 2025.
package qrbill

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode/utf8"
)

// Address is a structured (type S) address.
type Address struct {
	Name           string // max 70
	Street         string // max 70, optional
	BuildingNumber string // max 16, optional
	PostCode       string // max 16
	Town           string // max 35
	Country        string // ISO 3166-1 alpha-2
}

// Bill is the content of one QR-bill.
type Bill struct {
	IBAN      string // IBAN or QR-IBAN of the creditor (spaces allowed)
	Creditor  Address
	Amount    int64  // in Rappen; 0 means "amount left blank"
	Currency  string // CHF or EUR
	Debtor    *Address
	Reference string // QR reference with a QR-IBAN, otherwise creditor reference (RF...) or empty
	Message   string // unstructured message, max 140
}

const maxPayload = 997

// Reference types of the QR code.
const (
	RefQR       = "QRR"  // QR reference, only with a QR-IBAN
	RefCreditor = "SCOR" // creditor reference ISO 11649, only with an IBAN
	RefNone     = "NON"  // no reference, only with an IBAN
)

// RefType returns the reference type of the bill and checks that it fits
// the IBAN: a QR-IBAN needs a QR reference, an IBAN a creditor reference
// or none.
func (b Bill) RefType() (string, error) {
	iban := compact(b.IBAN)
	if err := validateIBAN(iban); err != nil {
		return "", err
	}
	ref := compact(b.Reference)
	switch {
	case IsQRIBAN(iban):
		return RefQR, ValidateQRReference(ref)
	case ref == "":
		return RefNone, nil
	case strings.HasPrefix(ref, "RF"):
		return RefCreditor, ValidateCreditorReference(ref)
	}
	return "", fmt.Errorf("reference %q: with the IBAN %s (not a QR-IBAN) only a creditor reference (RF...) or none is allowed", ref, FormatIBAN(iban))
}

// Validate checks the bill against the rules of the implementation
// guidelines.
func (b Bill) Validate() error {
	if _, err := b.RefType(); err != nil {
		return err
	}
	if err := b.Creditor.validate("creditor"); err != nil {
		return err
	}
	if b.Debtor != nil {
		if err := b.Debtor.validate("debtor"); err != nil {
			return err
		}
	}
	if b.Currency != "CHF" && b.Currency != "EUR" {
		return fmt.Errorf("currency %q: must be CHF or EUR", b.Currency)
	}
	if b.Amount < 0 || b.Amount > 99999999999 {
		return fmt.Errorf("amount %d Rappen out of range", b.Amount)
	}
	if utf8.RuneCountInString(b.Message) > 140 {
		return errors.New("message longer than 140 characters")
	}
	if err := checkChars("message", b.Message); err != nil {
		return err
	}
	return nil
}

// allowed reports whether r is in the character set of the Swiss Payment
// Standards (Basic Latin, Latin-1 Supplement, Latin Extended-A, Ș ș Ț ț
// and €), without control characters.
func allowed(r rune) bool {
	switch {
	case r >= 0x20 && r <= 0x7E, r >= 0xA0 && r <= 0x17F, r >= 0x218 && r <= 0x21B, r == 0x20AC:
		return true
	}
	return false
}

func checkChars(field, value string) error {
	for _, r := range value {
		if !allowed(r) {
			return fmt.Errorf("%s contains the character %q, which the QR-bill does not allow", field, r)
		}
	}
	return nil
}

func (a Address) validate(role string) error {
	fields := []struct {
		name, value string
		maxLen      int
		required    bool
	}{
		{"name", a.Name, 70, true},
		{"street", a.Street, 70, false},
		{"building number", a.BuildingNumber, 16, false},
		{"post code", a.PostCode, 16, true},
		{"town", a.Town, 35, true},
	}
	for _, f := range fields {
		if f.required && strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("%s %s is required", role, f.name)
		}
		if utf8.RuneCountInString(f.value) > f.maxLen {
			return fmt.Errorf("%s %s longer than %d characters", role, f.name, f.maxLen)
		}
		if err := checkChars(role+" "+f.name, f.value); err != nil {
			return err
		}
	}
	if len(a.Country) != 2 || a.Country[0] < 'A' || a.Country[0] > 'Z' || a.Country[1] < 'A' || a.Country[1] > 'Z' {
		return fmt.Errorf("%s country %q: want a two-letter ISO code", role, a.Country)
	}
	return nil
}

// Payload returns the content of the QR code (LF separated, no trailing
// line break). Call Validate first.
func (b Bill) Payload() (string, error) {
	if err := b.Validate(); err != nil {
		return "", err
	}
	refType, _ := b.RefType()
	amount := ""
	if b.Amount > 0 {
		amount = fmt.Sprintf("%d.%02d", b.Amount/100, b.Amount%100)
	}
	lines := []string{"SPC", "0200", "1", compact(b.IBAN)}
	lines = append(lines, b.Creditor.lines()...)
	lines = append(lines, "", "", "", "", "", "", "") // ultimate creditor (reserved)
	lines = append(lines, amount, b.Currency)
	if b.Debtor != nil {
		lines = append(lines, b.Debtor.lines()...)
	} else {
		lines = append(lines, "", "", "", "", "", "", "")
	}
	lines = append(lines, refType, compact(b.Reference), b.Message, "EPD")
	p := strings.Join(lines, "\n")
	if utf8.RuneCountInString(p) > maxPayload {
		return "", fmt.Errorf("QR payload has %d characters, the maximum is %d", utf8.RuneCountInString(p), maxPayload)
	}
	return p, nil
}

func (a Address) lines() []string {
	return []string{"S", a.Name, a.Street, a.BuildingNumber, a.PostCode, a.Town, a.Country}
}

// PrintLines returns the address as printed on the payment part:
// name, "street number", "post code town".
func (a Address) PrintLines() []string {
	out := []string{a.Name}
	if s := strings.TrimSpace(a.Street + " " + a.BuildingNumber); s != "" {
		out = append(out, s)
	}
	pc := strings.TrimSpace(a.PostCode + " " + a.Town)
	if a.Country != "" && a.Country != "CH" && a.Country != "LI" {
		pc = a.Country + "-" + pc
	}
	return append(out, pc)
}

func compact(s string) string { return strings.ToUpper(strings.ReplaceAll(s, " ", "")) }

// validateIBAN checks a compact Swiss or Liechtenstein IBAN: country,
// check digits, a five-digit institution ID and the mod 97 checksum.
func validateIBAN(iban string) error {
	if len(iban) != 21 || (iban[:2] != "CH" && iban[:2] != "LI") || strings.Trim(iban[2:9], "0123456789") != "" {
		return fmt.Errorf("IBAN %q: want a 21-character CH or LI IBAN", iban)
	}
	m, err := mod97(iban[4:] + iban[:4])
	if err != nil {
		return fmt.Errorf("IBAN %q contains an invalid character", iban)
	}
	if m != 1 {
		return fmt.Errorf("IBAN %s: wrong check digits", FormatIBAN(iban))
	}
	return nil
}

// IsQRIBAN reports whether the (compact) IBAN has a QR institution ID.
func IsQRIBAN(iban string) bool {
	iban = compact(iban)
	if len(iban) < 9 {
		return false
	}
	iid := iban[4:9]
	for _, c := range iid {
		if c < '0' || c > '9' {
			return false
		}
	}
	return iid >= "30000" && iid <= "31999"
}

// ValidateQRReference checks length and the recursive modulo-10 check digit.
func ValidateQRReference(ref string) error {
	ref = compact(ref)
	if len(ref) != 27 {
		return fmt.Errorf("QR reference %q: want 27 digits", ref)
	}
	for _, c := range ref {
		if c < '0' || c > '9' {
			return fmt.Errorf("QR reference %q: digits only", ref)
		}
	}
	if CheckDigit(ref[:26]) != ref[26] {
		return fmt.Errorf("QR reference %q: wrong check digit", ref)
	}
	return nil
}

// CheckDigit returns the modulo-10 recursive check digit of a digit string.
func CheckDigit(digits string) byte {
	table := [10]int{0, 9, 4, 6, 8, 2, 7, 1, 3, 5}
	carry := 0
	for _, c := range digits {
		carry = table[(carry+int(c-'0'))%10]
	}
	return byte('0' + (10-carry)%10)
}

// FormatIBAN groups an IBAN in blocks of four.
func FormatIBAN(iban string) string {
	return group(compact(iban), 4, false)
}

// FormatReference groups a reference for print: a QR reference in blocks
// of five from the right (the first block has two digits), a creditor
// reference in blocks of four.
func FormatReference(ref string) string {
	ref = compact(ref)
	if strings.HasPrefix(ref, "RF") {
		return group(ref, 4, false)
	}
	return group(ref, 5, true)
}

// ValidateCreditorReference checks a creditor reference (ISO 11649):
// "RF", two check digits, 1 to 21 letters or digits, modulo 97 = 1.
func ValidateCreditorReference(ref string) error {
	ref = compact(ref)
	if len(ref) < 5 || len(ref) > 25 || !strings.HasPrefix(ref, "RF") || ref[2] < '0' || ref[2] > '9' || ref[3] < '0' || ref[3] > '9' {
		return fmt.Errorf("creditor reference %q: want RF, two check digits and 1 to 21 letters or digits", ref)
	}
	m, err := mod97(ref[4:] + ref[:4])
	if err != nil {
		return fmt.Errorf("creditor reference %q: %w", ref, err)
	}
	if m != 1 {
		return fmt.Errorf("creditor reference %q: wrong check digits", ref)
	}
	return nil
}

// CreditorReference returns the creditor reference (ISO 11649) for a
// payload of 1 to 21 letters or digits.
func CreditorReference(payload string) (string, error) {
	payload = compact(payload)
	if payload == "" || len(payload) > 21 {
		return "", fmt.Errorf("creditor reference payload %q: want 1 to 21 characters", payload)
	}
	m, err := mod97(payload + "RF00")
	if err != nil {
		return "", fmt.Errorf("creditor reference payload %q: %w", payload, err)
	}
	return fmt.Sprintf("RF%02d%s", 98-m, payload), nil
}

// QRReference returns the QR reference for 26 digits (check digit added).
func QRReference(digits string) (string, error) {
	if len(digits) != 26 || strings.Trim(digits, "0123456789") != "" {
		return "", fmt.Errorf("QR reference payload %q: want 26 digits", digits)
	}
	return digits + string(CheckDigit(digits)), nil
}

// mod97 returns s modulo 97, letters counted as 10 (A) to 35 (Z).
func mod97(s string) (int64, error) {
	var digits strings.Builder
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			digits.WriteRune(c)
		case c >= 'A' && c <= 'Z':
			fmt.Fprintf(&digits, "%d", c-'A'+10)
		default:
			return 0, fmt.Errorf("invalid character %q", c)
		}
	}
	n, _ := new(big.Int).SetString(digits.String(), 10)
	return new(big.Int).Mod(n, big.NewInt(97)).Int64(), nil
}

func group(s string, n int, fromRight bool) string {
	var parts []string
	if fromRight {
		for len(s) > n {
			parts = append([]string{s[len(s)-n:]}, parts...)
			s = s[:len(s)-n]
		}
		if s != "" {
			parts = append([]string{s}, parts...)
		}
	} else {
		for len(s) > n {
			parts = append(parts, s[:n])
			s = s[n:]
		}
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

// FormatAmount formats Rappen for the payment part: blank-separated
// thousands and two decimals ("1 234.50").
func FormatAmount(rappen int64) string {
	whole := fmt.Sprintf("%d", rappen/100)
	return group(whole, 3, true) + fmt.Sprintf(".%02d", rappen%100)
}
