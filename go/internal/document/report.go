package document

import (
	"math/big"
	"time"

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/i18n"
)

// Report is the content of the annual report.
type Report struct {
	LogoFile string
	Title    string // e.g. the name of the owners' association
	Year     int
	Date     time.Time
	Users    []billing.UserYear
	Text     i18n.T // language of the report
}

// RenderReport returns the annual report as a PDF: per user one table of
// the monthly energy and costs (VAT included) with the year's total.
func RenderReport(r Report) ([]byte, error) {
	t := r.Text
	heading := t.F("report.heading", r.Year)
	c := newCanvas(heading, r.Date)
	const left, right, bottom = 20.0, pageW - 20, pageH - 20
	const rowH = 7.0
	w := right - left
	cols := []float64{left, left + 0.4*w, left + 0.6*w, left + 0.8*w, right}

	header := func() float64 {
		c.logo(r.LogoFile, left, 12, 40, 14)
		c.font(true, 14)
		c.textRight(right, 14, heading)
		c.font(false, 9)
		sub := r.Title
		if sub != "" {
			sub += " · "
		}
		c.textRight(right, 21, sub+t.F("report.created", r.Date.Format("02.01.2006")))
		return 34
	}
	y := header()
	newPageIfNeeded := func(need float64) {
		if y+need > bottom {
			c.pdf.AddPage()
			y = header()
		}
	}
	cell := func(row []string, bold bool) {
		c.font(bold, 9)
		c.text(cols[0]+2, y+1.8, row[0])
		for i, v := range row[1:] {
			c.textRight(cols[i+2]-2, y+1.8, v)
		}
	}

	if len(r.Users) == 0 {
		c.font(false, 10)
		c.text(left, y, t.F("report.empty", r.Year))
	}
	sumEnergy := new(big.Rat)
	var sumGross, sumPaid int64
	for _, u := range r.Users {
		newPageIfNeeded(rowH * float64(len(u.Months)+3))
		name := u.UserName
		if name == "" {
			name = u.UserID
		}
		c.fillRect(left, y, right-left, rowH, 74, 77, 81)
		c.pdf.SetTextColor(255, 255, 255)
		c.font(true, 10)
		c.text(left+2, y+1.5, name)
		y += rowH
		c.fillRect(left, y, right-left, rowH, 225, 227, 230)
		c.pdf.SetTextColor(0, 0, 0)
		cell([]string{t.S("report.col.month"), t.S("report.col.kwh"), t.S("report.col.amount"), t.S("report.col.paid")}, true)
		y += rowH
		var paid int64
		for _, m := range u.Months {
			p := "–"
			if m.Paid != nil {
				p = billing.CHFGrouped(*m.Paid)
				paid += *m.Paid
			}
			cell([]string{MonthName(t, m.Month), billing.KWh(m.EnergyKWh, 3), billing.CHFGrouped(m.Cost.Gross), p}, false)
			y += rowH
		}
		c.pdf.SetStrokeColor(0, 0, 0)
		c.line(left, y, right, y, 0.3)
		cell([]string{t.S("report.total"), billing.KWh(u.TotalEnergy, 3), billing.CHFGrouped(u.TotalGross), billing.CHFGrouped(paid)}, true)
		y += rowH + 5
		sumEnergy.Add(sumEnergy, u.TotalEnergy)
		sumGross += u.TotalGross
		sumPaid += paid
	}
	if len(r.Users) > 1 {
		newPageIfNeeded(rowH * 2)
		c.line(left, y, right, y, 0.6)
		cell([]string{t.S("report.grand_total"), billing.KWh(sumEnergy, 3), billing.CHFGrouped(sumGross), billing.CHFGrouped(sumPaid)}, true)
	}
	return c.bytes()
}
