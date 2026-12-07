package document

import (
	"bytes"
	"image"
	"image/png"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/benascode/zaptec-billing-app/apps/internal/billing"
	"github.com/benascode/zaptec-billing-app/apps/internal/qrbill"
)

func rat(s string) *big.Rat {
	r, _ := new(big.Rat).SetString(s)
	return r
}

var tariff = billing.Tariff{PricePerKWh: rat("0.3277"), VATPercent: rat("8.1")}

func sampleInvoice() Invoice {
	energy := rat("152.346")
	return Invoice{
		Creditor:   qrbill.Address{Name: "Robert Schneider AG", Street: "Rue du Lac", BuildingNumber: "1268", PostCode: "2501", Town: "Biel", Country: "CH"},
		IBAN:       "CH44 3199 9123 0008 8901 2",
		Reference:  "21 00000 00003 13947 14300 09017",
		Debtor:     qrbill.Address{Name: "Pia-Maria Rutschmann-Schnyder", Street: "Grosse Marktgasse", BuildingNumber: "28", PostCode: "9400", Town: "Rorschach", Country: "CH"},
		Place:      "Biel",
		Date:       time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC),
		Period:     billing.Month{Year: 2026, Month: time.November},
		EnergyKWh:  energy,
		Tariff:     tariff,
		TariffName: "Hochtarif",
		Amount:     tariff.Cost(energy),
	}
}

// save writes the PDF to $DOCUMENT_OUT if set, for a visual check.
func save(t *testing.T, name string, pdf []byte) {
	t.Helper()
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("%s is not a PDF", name)
	}
	if dir := os.Getenv("DOCUMENT_OUT"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, name), pdf, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRenderInvoice(t *testing.T) {
	pdf, err := RenderInvoice(sampleInvoice())
	if err != nil {
		t.Fatal(err)
	}
	save(t, "invoice.pdf", pdf)
}

func TestRenderInvoiceWithLogo(t *testing.T) {
	inv := sampleInvoice()
	inv.LogoFile = filepath.Join(t.TempDir(), "logo.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 40, 12))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inv.LogoFile, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderInvoice(inv); err != nil {
		t.Fatal(err)
	}
	inv.LogoFile = filepath.Join(t.TempDir(), "missing.png")
	if _, err := RenderInvoice(inv); err == nil {
		t.Error("missing logo: no error")
	}
}

func TestRenderInvoiceRejectsInvalidBill(t *testing.T) {
	inv := sampleInvoice()
	inv.IBAN = "CH93 0076 2011 6238 5295 7" // not a QR-IBAN
	if _, err := RenderInvoice(inv); err == nil {
		t.Error("no error for a non-QR IBAN")
	}
}

func TestRenderReport(t *testing.T) {
	var sessions []billing.Session
	for i := range 40 {
		sessions = append(sessions, billing.Session{
			ID: string(rune('a' + i%26)), UserID: []string{"u1", "u2", "u3", "u4"}[i%4],
			UserName: []string{"Anna Muster", "Beat Beispiel", "Carla Test", "Dario Demo"}[i%4],
			EndedAt:  time.Date(2026, time.Month(i%12+1), 10, 0, 0, 0, 0, time.UTC), EnergyKWh: rat("23.456"),
		})
	}
	users := billing.Yearly(sessions, nil, tariff, time.UTC)
	pdf, err := RenderReport(Report{Title: "Beispiel-Eigentümergemeinschaft", Year: 2026, Date: time.Date(2027, 1, 1, 7, 0, 0, 0, time.UTC), Users: users})
	if err != nil {
		t.Fatal(err)
	}
	save(t, "report.pdf", pdf)
	if _, err := RenderReport(Report{Year: 2026, Date: time.Now()}); err != nil {
		t.Fatalf("empty report: %v", err)
	}
}
