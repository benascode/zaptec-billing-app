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

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/i18n"
	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
)

func rat(s string) *big.Rat {
	r, _ := new(big.Rat).SetString(s)
	return r
}

var tariff = billing.Tariff{Prices: []billing.Price{{PerKWh: rat("0.3277")}}, VATPercent: rat("8.1")}

func sampleInvoice() Invoice {
	bill, err := tariff.Bill([]billing.Session{{ID: "s", EndedAt: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), EnergyKWh: rat("152.346")}})
	if err != nil {
		panic(err)
	}
	return Invoice{
		Creditor:   qrbill.Address{Name: "Robert Schneider AG", Street: "Rue du Lac", BuildingNumber: "1268", PostCode: "2501", Town: "Biel", Country: "CH"},
		IBAN:       "CH44 3199 9123 0008 8901 2",
		Reference:  "21 00000 00003 13947 14300 09017",
		Debtor:     qrbill.Address{Name: "Pia-Maria Rutschmann-Schnyder", Street: "Grosse Marktgasse", BuildingNumber: "28", PostCode: "9400", Town: "Rorschach", Country: "CH"},
		Place:      "Biel",
		Date:       time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC),
		Period:     billing.Month{Year: 2026, Month: time.November},
		Location:   time.UTC,
		Bill:       bill,
		VATPercent: tariff.VATPercent,
		TariffName: "Hochtarif",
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
	users, err := billing.Yearly(sessions, nil, tariff, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := RenderReport(Report{Title: "Beispiel-Eigentümergemeinschaft", Year: 2026, Date: time.Date(2027, 1, 1, 7, 0, 0, 0, time.UTC), Users: users})
	if err != nil {
		t.Fatal(err)
	}
	save(t, "report.pdf", pdf)
	if _, err := RenderReport(Report{Year: 2026, Date: time.Now()}); err != nil {
		t.Fatalf("empty report: %v", err)
	}
}

func TestRenderInvoiceWithSeveralPrices(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2027, 4, d, 0, 0, 0, 0, time.UTC) }
	tr := billing.Tariff{VATPercent: rat("8.1"), Prices: []billing.Price{
		{PerKWh: rat("0.2574")}, {From: day(10), PerKWh: rat("0.2120")}, {From: day(20), PerKWh: rat("0.3000")},
	}}
	inv := sampleInvoice()
	inv.Period = billing.Month{Year: 2027, Month: time.April}
	var err error
	inv.Bill, err = tr.Bill([]billing.Session{
		{ID: "a", EndedAt: day(2), EnergyKWh: rat("10")},
		{ID: "b", EndedAt: day(12), EnergyKWh: rat("20")},
		{ID: "c", EndedAt: day(25), EnergyKWh: rat("30")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := span(inv.Bill.Lines[0], inv.Period, time.UTC); got != "01.04.–09.04.2027" {
		t.Errorf("first span %q", got)
	}
	if got := span(inv.Bill.Lines[2], inv.Period, time.UTC); got != "20.04.–30.04.2027" {
		t.Errorf("last span %q", got)
	}
	pdf, err := RenderInvoice(inv)
	if err != nil {
		t.Fatal(err)
	}
	save(t, "invoice-prices.pdf", pdf)

	inv.Bill.Lines = append(inv.Bill.Lines, inv.Bill.Lines[0])
	if _, err := RenderInvoice(inv); err == nil {
		t.Error("four price lines: no error")
	}
}

func TestRenderInvoiceWithTwoInstallations(t *testing.T) {
	inv := sampleInvoice()
	day := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	var err error
	inv.Bill, err = tariff.Bill([]billing.Session{
		{ID: "a", InstallationID: "i-2", InstallationName: "Tiefgarage Süd", EndedAt: day, EnergyKWh: rat("10")},
		{ID: "b", InstallationID: "i-1", InstallationName: "Tiefgarage Nord", EndedAt: day, EnergyKWh: rat("20")},
		{ID: "c", InstallationID: "i-1", InstallationName: "Tiefgarage Nord", EndedAt: day, EnergyKWh: rat("5")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if inv.Bill.Installations != 2 || len(inv.Bill.Lines) != 2 || inv.Bill.Lines[0].InstallationName != "Tiefgarage Nord" ||
		inv.Bill.Lines[0].EnergyKWh.Cmp(rat("25")) != 0 {
		t.Fatalf("bill %+v", inv.Bill)
	}
	pdf, err := RenderInvoice(inv)
	if err != nil {
		t.Fatal(err)
	}
	save(t, "invoice-installations.pdf", pdf)
	if got := installationName(i18n.T{}, billing.Line{InstallationID: "0123456789abcdef"}); got != "Installation 01234567" {
		t.Errorf("fallback name %q", got)
	}
}

func TestRenderInFrench(t *testing.T) {
	fr, err := i18n.For("fr")
	if err != nil {
		t.Fatal(err)
	}
	inv := sampleInvoice()
	inv.Text = fr
	pdf, err := RenderInvoice(inv)
	if err != nil {
		t.Fatal(err)
	}
	save(t, "invoice-fr.pdf", pdf)
	if got := MonthName(fr, inv.Period); got != "novembre 2026" {
		t.Errorf("month %q", got)
	}
	rep, err := RenderReport(Report{Year: 2026, Date: time.Now(), Text: fr})
	if err != nil {
		t.Fatal(err)
	}
	save(t, "report-fr.pdf", rep)
}

// The longest description of every language leaves room for a large amount
// in the same row.
func TestInvoiceTextsFit(t *testing.T) {
	const left, right = 20.0, pageW - 20
	descX, amountRight := left+45+2, right-2
	c := newCanvas("t", time.Now())
	c.font(false, 10)
	amount := c.width("CHF 99'999.95")
	for _, lang := range i18n.Languages {
		tr, _ := i18n.For(lang)
		for m := time.January; m <= time.December; m++ {
			month := tr.Month(2026, m)
			for _, s := range []string{
				tr.F("invoice.line.single", month),
				tr.F("invoice.line.multi", "Tiefgarage Nord-West, 01.09.–30.09.2026"),
				tr.F("invoice.line.price", "Hochtarif Sommer", "0.2574"),
			} {
				if w := c.width(s); descX+w > amountRight-amount-3 {
					t.Errorf("%s: %q is %.1f mm wide, %.1f mm fit", lang, s, w, amountRight-amount-3-descX)
				}
			}
		}
	}
}
