// Package billing turns charging sessions into amounts: energy per user and
// period, costs rounded to 5 Rappen and the VAT contained in them. All
// arithmetic is exact (math/big.Rat); money is held in Rappen.
package billing

import (
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
)

// Session is one finished charging session as stored in the database.
type Session struct {
	ID        string
	UserID    string
	UserName  string
	UserEmail string
	// Installation of the charger; invoices show the name when a user
	// charged at more than one.
	InstallationID   string
	InstallationName string
	EndedAt          time.Time
	EnergyKWh        *big.Rat
}

// Usage is the energy one user charged in a period. Name and e-mail are
// taken from the user's latest session in that period.
type Usage struct {
	UserID    string
	UserName  string
	UserEmail string
	EnergyKWh *big.Rat
	Sessions  []Session
	latest    time.Time
}

// Month is the first day (00:00, location loc) of a calendar month.
type Month struct {
	Year  int
	Month time.Month
}

// Start returns the first instant of the month in loc.
func (m Month) Start(loc *time.Location) time.Time {
	return time.Date(m.Year, m.Month, 1, 0, 0, 0, 0, loc)
}

// End returns the first instant of the following month in loc.
func (m Month) End(loc *time.Location) time.Time {
	return m.Start(loc).AddDate(0, 1, 0)
}

// Prev returns the month before m.
func (m Month) Prev() Month {
	t := time.Date(m.Year, m.Month, 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	return Month{t.Year(), t.Month()}
}

// String formats the month as YYYY-MM.
func (m Month) String() string { return fmt.Sprintf("%04d-%02d", m.Year, int(m.Month)) }

// MonthOf returns the month t falls into in loc.
func MonthOf(t time.Time, loc *time.Location) Month {
	t = t.In(loc)
	return Month{t.Year(), t.Month()}
}

// ParseMonth parses YYYY-MM.
func ParseMonth(s string) (Month, error) {
	t, err := time.Parse("2006-01", s)
	if err != nil {
		return Month{}, fmt.Errorf("month %q: want YYYY-MM", s)
	}
	return Month{t.Year(), t.Month()}, nil
}

// Unassigned counts the sessions without a user and their energy; they
// cannot be billed.
func Unassigned(sessions []Session) (int, *big.Rat) {
	n, kwh := 0, new(big.Rat)
	for _, s := range sessions {
		if s.UserID == "" && s.EnergyKWh != nil {
			n++
			kwh.Add(kwh, s.EnergyKWh)
		}
	}
	return n, kwh
}

// SumByUser adds up the energy per user. Sessions without a user are
// skipped. The result is sorted by user name, then user ID.
func SumByUser(sessions []Session) []Usage {
	byUser := map[string]*Usage{}
	for _, s := range sessions {
		if s.UserID == "" {
			continue
		}
		u, ok := byUser[s.UserID]
		if !ok {
			u = &Usage{UserID: s.UserID, EnergyKWh: new(big.Rat)}
			byUser[s.UserID] = u
		}
		u.EnergyKWh.Add(u.EnergyKWh, s.EnergyKWh)
		u.Sessions = append(u.Sessions, s)
		if !s.EndedAt.Before(u.latest) {
			u.latest = s.EndedAt
			u.UserName = s.UserName
			u.UserEmail = s.UserEmail
		}
	}
	out := make([]Usage, 0, len(byUser))
	for _, u := range byUser {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UserName != out[j].UserName {
			return out[i].UserName < out[j].UserName
		}
		return out[i].UserID < out[j].UserID
	})
	return out
}

// Amount is a gross amount and the VAT it contains, in Rappen.
type Amount struct {
	Gross int64
	Net   int64
	VAT   int64
}

// Split returns the net amount and VAT contained in gross (Rappen).
func (t Tariff) Split(gross int64) Amount {
	net := roundHalfUp(new(big.Rat).Quo(big.NewRat(gross, 1), t.vatFactor()))
	return Amount{Gross: gross, Net: net, VAT: gross - net}
}

// vatFactor is 1 + VAT rate.
func (t Tariff) vatFactor() *big.Rat {
	return new(big.Rat).Add(big.NewRat(1, 1), new(big.Rat).Quo(t.VATPercent, big.NewRat(100, 1)))
}

// roundHalfUp rounds a non-negative rational to the nearest integer,
// halves away from zero.
func roundHalfUp(r *big.Rat) int64 {
	neg := r.Sign() < 0
	a := new(big.Rat).Abs(r)
	a.Add(a, big.NewRat(1, 2))
	q := new(big.Int).Quo(a.Num(), a.Denom())
	v := q.Int64()
	if neg {
		return -v
	}
	return v
}

// CHF formats Rappen as "1234.50" (the format the QR bill requires).
func CHF(rappen int64) string {
	sign := ""
	if rappen < 0 {
		sign, rappen = "-", -rappen
	}
	return fmt.Sprintf("%s%d.%02d", sign, rappen/100, rappen%100)
}

// CHFGrouped formats Rappen with ' as thousands separator: "1'234.50".
func CHFGrouped(rappen int64) string {
	s := CHF(rappen)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	intPart, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte('\'')
		}
		b.WriteRune(c)
	}
	return sign + b.String() + "." + frac
}

// KWh formats energy with the given number of decimals.
func KWh(energy *big.Rat, decimals int) string {
	return energy.FloatString(decimals)
}

// ParseDecimal parses a decimal string such as "12.345" exactly.
func ParseDecimal(s string) (*big.Rat, error) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok {
		return nil, fmt.Errorf("not a decimal number: %q", s)
	}
	return r, nil
}

// MonthlyRow is one user's energy and cost in one month.
type MonthlyRow struct {
	Month     Month
	EnergyKWh *big.Rat
	Cost      Amount
	Paid      *int64 // Rappen received; nil when not invoiced with a reference
}

// UserYear is one user's monthly breakdown and totals for a year.
type UserYear struct {
	UserID      string
	UserName    string
	UserEmail   string
	Months      []MonthlyRow
	TotalEnergy *big.Rat
	TotalGross  int64
}

// Recorded is an invoice that was sent: the energy and amount the user was
// actually billed for a month.
type Recorded struct {
	UserID    string
	Period    Month
	EnergyKWh *big.Rat
	Gross     int64
	Reference string // empty for invoices sent before references existed
	Paid      int64  // Rappen received with Reference
}

// Yearly groups the sessions of one year by user and month. Months that
// were invoiced show the invoiced energy and amount (so the report matches
// the invoices even after a later correction); other months are priced
// with t and rounded like an invoice.
func Yearly(sessions []Session, recorded []Recorded, t Tariff, loc *time.Location) ([]UserYear, error) {
	type key struct {
		user  string
		month Month
	}
	byMonth := map[key][]Session{}
	months := map[string][]Month{}
	var named []Session
	for _, s := range sessions {
		if s.UserID == "" {
			continue
		}
		k := key{s.UserID, MonthOf(s.EndedAt, loc)}
		if _, ok := byMonth[k]; !ok {
			months[s.UserID] = append(months[s.UserID], k.month)
		}
		byMonth[k] = append(byMonth[k], s)
		named = append(named, s)
	}
	invoiced := map[key]Recorded{}
	for _, r := range recorded {
		k := key{r.UserID, r.Period}
		invoiced[k] = r
		if _, ok := byMonth[k]; !ok && len(months[r.UserID]) > 0 {
			byMonth[k] = nil
			months[r.UserID] = append(months[r.UserID], r.Period)
		}
	}
	var out []UserYear
	for _, u := range SumByUser(named) {
		y := UserYear{UserID: u.UserID, UserName: u.UserName, UserEmail: u.UserEmail, TotalEnergy: new(big.Rat)}
		ms := months[u.UserID]
		sort.Slice(ms, func(i, j int) bool { return ms[i].String() < ms[j].String() })
		for _, m := range ms {
			k := key{u.UserID, m}
			row := MonthlyRow{Month: m}
			if r, ok := invoiced[k]; ok {
				row.EnergyKWh, row.Cost = r.EnergyKWh, t.Split(r.Gross)
				if r.Reference != "" {
					paid := r.Paid
					row.Paid = &paid
				}
			} else {
				bill, err := t.Bill(byMonth[k])
				if err != nil {
					return nil, fmt.Errorf("%s, %s: %w", u.UserID, m, err)
				}
				row.EnergyKWh, row.Cost = bill.EnergyKWh, bill.Amount
			}
			y.Months = append(y.Months, row)
			y.TotalEnergy.Add(y.TotalEnergy, row.EnergyKWh)
			y.TotalGross += row.Cost.Gross
		}
		out = append(out, y)
	}
	return out, nil
}

// Decimal formats a rational with a terminating decimal expansion exactly
// (as the sum of API decimals always is); others get 12 decimals.
func Decimal(r *big.Rat) string {
	d := new(big.Int).Set(r.Denom())
	n := 0
	for _, p := range []int64{2, 5} {
		bp := big.NewInt(p)
		for new(big.Int).Mod(d, bp).Sign() == 0 {
			d.Quo(d, bp)
		}
	}
	if d.Cmp(big.NewInt(1)) != 0 {
		return r.FloatString(12)
	}
	for ten := big.NewInt(1); new(big.Int).Mod(ten, r.Denom()).Sign() != 0; n++ {
		ten.Mul(ten, big.NewInt(10))
	}
	return r.FloatString(n)
}
