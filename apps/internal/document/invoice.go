package document

import (
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/benascode/zaptec-billing-app/apps/internal/billing"
	"github.com/benascode/zaptec-billing-app/apps/internal/qrbill"
)

// Invoice is the content of one monthly invoice.
type Invoice struct {
	LogoFile   string
	Creditor   qrbill.Address // payee, printed top left and on the payment part
	IBAN       string         // QR-IBAN of the creditor
	Reference  string         // QR reference
	Debtor     qrbill.Address // the user, printed in the address window
	Place      string         // place of issue ("Zürich, 01.12.2026")
	Date       time.Time
	Period     billing.Month
	EnergyKWh  *big.Rat
	Tariff     billing.Tariff
	TariffName string // e.g. "Hochtarif"
	Amount     billing.Amount
}

var monthNames = [...]string{"Januar", "Februar", "März", "April", "Mai", "Juni",
	"Juli", "August", "September", "Oktober", "November", "Dezember"}

// MonthName returns the German name of a month and its year.
func MonthName(m billing.Month) string {
	return fmt.Sprintf("%s %d", monthNames[m.Month-1], m.Year)
}

// RenderInvoice returns the invoice as a PDF.
func RenderInvoice(inv Invoice) ([]byte, error) {
	c := newCanvas("Rechnung "+MonthName(inv.Period), inv.Date)
	const left, right = 20.0, pageW - 20
	lineH := 12 * ptMM * 1.25

	c.logo(inv.LogoFile, left, 12, 50, 18)
	c.font(false, 10)
	c.lines(left, 35, lineH, inv.Creditor.PrintLines()...)
	c.lines(125, 55, lineH, inv.Debtor.PrintLines()...)

	c.font(true, 14)
	c.text(left, 95, "Rechnung "+MonthName(inv.Period))
	c.font(false, 10)
	c.textRight(right, 105, fmt.Sprintf("%s, %s", inv.Place, inv.Date.Format("02.01.2006")))

	// Items: energy (net), VAT rate, VAT amount, total.
	cols := []float64{left, left + 20, left + 45, right}
	y := 115.0
	c.fillRect(left, y, right-left, 8, 74, 77, 81)
	c.pdf.SetTextColor(255, 255, 255)
	c.font(true, 10)
	c.text(cols[0]+2, y+2, "Pos.")
	c.text(cols[1]+2, y+2, "kWh")
	c.text(cols[2]+2, y+2, "Bezeichnung")
	c.textRight(cols[3]-2, y+2, "Betrag")
	c.pdf.SetTextColor(0, 0, 0)

	y += 11
	c.font(false, 10)
	c.text(cols[0]+2, y, "1")
	c.text(cols[1]+2, y, billing.KWh(inv.EnergyKWh, 2))
	desc := []string{
		"Strom für die Ladestation, " + MonthName(inv.Period),
		fmt.Sprintf("%s à CHF %s/kWh inkl. MwSt.", strings.TrimSpace(inv.TariffName), inv.Tariff.PricePerKWh.FloatString(4)),
	}
	c.textRight(cols[3]-2, y, "CHF "+billing.CHFGrouped(inv.Amount.Net))
	y = c.lines(cols[2]+2, y, lineH, desc...) + 2
	c.pdf.SetStrokeColor(180, 180, 180)
	c.line(left, y, right, y, 0.2)
	y += 3
	vat := strings.TrimRight(strings.TrimRight(inv.Tariff.VATPercent.FloatString(2), "0"), ".")
	c.text(cols[2]+2, y, "MwSt. "+vat+" %")
	c.textRight(cols[3]-2, y, "CHF "+billing.CHFGrouped(inv.Amount.VAT))
	y += lineH + 2
	c.line(left, y, right, y, 0.2)
	y += 3
	c.font(true, 10)
	c.text(cols[2]+2, y, "Rechnungstotal")
	c.textRight(cols[3]-2, y, "CHF "+billing.CHFGrouped(inv.Amount.Gross))
	y += lineH + 1
	c.pdf.SetStrokeColor(0, 0, 0)
	c.line(left, y, right, y, 0.4)

	debtor := inv.Debtor
	c.paymentPart(qrbill.Bill{
		IBAN:      inv.IBAN,
		Creditor:  inv.Creditor,
		Amount:    inv.Amount.Gross,
		Currency:  "CHF",
		Debtor:    &debtor,
		Reference: inv.Reference,
		Message:   "Ladestation " + MonthName(inv.Period),
	})
	return c.bytes()
}
