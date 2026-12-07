package document

import (
	"fmt"
	"math/big"
	"time"

	"github.com/benascode/zaptec-billing-app/apps/internal/billing"
)

// Report is the content of the annual report.
type Report struct {
	LogoFile string
	Title    string // e.g. the name of the owners' association
	Year     int
	Date     time.Time
	Users    []billing.UserYear
}

// RenderReport returns the annual report as a PDF: per user one table of
// the monthly energy and costs (VAT included) with the year's total.
func RenderReport(r Report) ([]byte, error) {
	heading := fmt.Sprintf("Ladestationen – Jahresbericht %d", r.Year)
	c := newCanvas(heading, r.Date)
	const left, right, bottom = 20.0, pageW - 20, pageH - 20
	const rowH = 7.0
	cols := []float64{left, left + (right-left)/3, left + 2*(right-left)/3, right}

	header := func() float64 {
		c.logo(r.LogoFile, left, 12, 40, 14)
		c.font(true, 14)
		c.textRight(right, 14, heading)
		c.font(false, 9)
		sub := r.Title
		if sub != "" {
			sub += " · "
		}
		c.textRight(right, 21, sub+"erstellt am "+r.Date.Format("02.01.2006"))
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
		c.textRight(cols[2]-2, y+1.8, row[1])
		c.textRight(cols[3]-2, y+1.8, row[2])
	}

	if len(r.Users) == 0 {
		c.font(false, 10)
		c.text(left, y, fmt.Sprintf("Keine Ladevorgänge im Jahr %d.", r.Year))
	}
	sumEnergy := new(big.Rat)
	var sumGross int64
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
		cell([]string{"Monat", "kWh", "Betrag CHF"}, true)
		y += rowH
		for _, m := range u.Months {
			cell([]string{MonthName(m.Month), billing.KWh(m.EnergyKWh, 3), billing.CHFGrouped(m.Cost.Gross)}, false)
			y += rowH
		}
		c.pdf.SetStrokeColor(0, 0, 0)
		c.line(left, y, right, y, 0.3)
		cell([]string{"Total", billing.KWh(u.TotalEnergy, 3), billing.CHFGrouped(u.TotalGross)}, true)
		y += rowH + 5
		sumEnergy.Add(sumEnergy, u.TotalEnergy)
		sumGross += u.TotalGross
	}
	if len(r.Users) > 1 {
		newPageIfNeeded(rowH * 2)
		c.line(left, y, right, y, 0.6)
		cell([]string{"Gesamttotal", billing.KWh(sumEnergy, 3), billing.CHFGrouped(sumGross)}, true)
	}
	return c.bytes()
}
