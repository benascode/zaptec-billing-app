package document

import (
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/i18n"
	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
)

// Invoice is the content of one monthly invoice.
type Invoice struct {
	LogoFile   string
	Creditor   qrbill.Address // payee, printed top left and on the payment part
	IBAN       string         // IBAN or QR-IBAN of the creditor
	Reference  string         // payment reference (see billing.Reference)
	Debtor     qrbill.Address // the user, printed in the address window
	Place      string         // place of issue ("Zürich, 01.12.2026")
	Date       time.Time
	Period     billing.Month
	Location   *time.Location // time zone of the period
	Bill       billing.Bill
	VATPercent *big.Rat
	TariffName string // e.g. "Hochtarif"
	Text       i18n.T // language of the invoice
}

// maxLines is how many price lines fit above the payment part.
const maxLines = 3

// MonthName returns the name of a month and its year in the language of t.
func MonthName(t i18n.T, m billing.Month) string { return t.Month(m.Year, m.Month) }

// RenderInvoice returns the invoice as a PDF.
func RenderInvoice(inv Invoice) ([]byte, error) {
	t := inv.Text
	month := MonthName(t, inv.Period)
	c := newCanvas(t.F("invoice.title", month), inv.Date)
	const left, right = 20.0, pageW - 20
	lineH := 12 * ptMM * 1.25

	c.logo(inv.LogoFile, left, 12, 50, 18)
	c.font(false, 10)
	c.lines(left, 35, lineH, inv.Creditor.PrintLines()...)
	c.lines(125, 55, lineH, inv.Debtor.PrintLines()...)

	c.font(true, 14)
	c.text(left, 95, t.F("invoice.title", month))
	c.font(false, 10)
	c.textRight(right, 105, fmt.Sprintf("%s, %s", inv.Place, inv.Date.Format("02.01.2006")))

	// Items: energy (net), VAT rate, VAT amount, total.
	cols := []float64{left, left + 20, left + 45, right}
	y := 115.0
	c.fillRect(left, y, right-left, 8, 74, 77, 81)
	c.pdf.SetTextColor(255, 255, 255)
	c.font(true, 10)
	c.text(cols[0]+2, y+2, t.S("invoice.col.pos"))
	c.text(cols[1]+2, y+2, t.S("invoice.col.kwh"))
	c.text(cols[2]+2, y+2, t.S("invoice.col.desc"))
	c.textRight(cols[3]-2, y+2, t.S("invoice.col.amount"))
	c.pdf.SetTextColor(0, 0, 0)

	if n := len(inv.Bill.Lines); n == 0 || n > maxLines {
		return nil, fmt.Errorf("invoice with %d price lines (1 to %d fit)", n, maxLines)
	}
	y += 11
	c.font(false, 10)
	prices := map[time.Time]bool{}
	for _, l := range inv.Bill.Lines {
		prices[l.Price.From] = true
	}
	for i, l := range inv.Bill.Lines {
		head := t.F("invoice.line.single", month)
		if len(inv.Bill.Lines) > 1 {
			var parts []string
			if inv.Bill.Installations > 1 {
				parts = append(parts, installationName(t, l))
			}
			if len(prices) > 1 {
				parts = append(parts, span(l, inv.Period, inv.Location))
			}
			head = t.F("invoice.line.multi", strings.Join(parts, ", "))
		}
		c.text(cols[0]+2, y, fmt.Sprint(i+1))
		c.text(cols[1]+2, y, billing.KWh(l.EnergyKWh, 2))
		c.textRight(cols[3]-2, y, "CHF "+billing.CHFGrouped(l.Net))
		y = c.lines(cols[2]+2, y, lineH, head,
			t.F("invoice.line.price", strings.TrimSpace(inv.TariffName), l.Price.PerKWh.FloatString(4))) + 2
	}
	c.pdf.SetStrokeColor(180, 180, 180)
	c.line(left, y, right, y, 0.2)
	y += 3
	vat := strings.TrimRight(strings.TrimRight(inv.VATPercent.FloatString(2), "0"), ".")
	c.text(cols[2]+2, y, t.F("invoice.vat", vat))
	c.textRight(cols[3]-2, y, "CHF "+billing.CHFGrouped(inv.Bill.VAT))
	y += lineH + 2
	c.line(left, y, right, y, 0.2)
	y += 3
	c.font(true, 10)
	c.text(cols[2]+2, y, t.S("invoice.total"))
	c.textRight(cols[3]-2, y, "CHF "+billing.CHFGrouped(inv.Bill.Gross))
	y += lineH + 1
	c.pdf.SetStrokeColor(0, 0, 0)
	c.line(left, y, right, y, 0.4)

	debtor := inv.Debtor
	c.paymentPart(t, qrbill.Bill{
		IBAN:      inv.IBAN,
		Creditor:  inv.Creditor,
		Amount:    inv.Bill.Gross,
		Currency:  "CHF",
		Debtor:    &debtor,
		Reference: inv.Reference,
		Message:   t.F("invoice.message", month),
	})
	return c.bytes()
}

// installationName is the installation's name, or the start of its ID.
func installationName(t i18n.T, l billing.Line) string {
	if l.InstallationName != "" {
		return l.InstallationName
	}
	id := l.InstallationID
	if len(id) > 8 {
		id = id[:8]
	}
	return t.F("invoice.installation", id)
}

// span returns the days of the period a price line covers, e.g.
// "01.03.–14.03.2027".
func span(l billing.Line, m billing.Month, loc *time.Location) string {
	from, to := m.Start(loc), m.End(loc)
	if l.Price.From.After(from) {
		from = l.Price.From.In(loc)
	}
	if !l.Until.IsZero() && l.Until.Before(to) {
		to = l.Until.In(loc)
	}
	return from.Format("02.01.") + "–" + to.AddDate(0, 0, -1).Format("02.01.2006")
}
