package billing

import (
	"math/big"
	"testing"
	"time"
)

func rat(s string) *big.Rat {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		panic(s)
	}
	return r
}

var tariff = Tariff{Prices: []Price{{PerKWh: rat("0.3277")}}, VATPercent: rat("8.1")}

// cost bills energy as one session.
func cost(t *testing.T, energy string) Amount {
	t.Helper()
	b, err := tariff.Bill([]Session{{ID: "s", EndedAt: time.Now(), EnergyKWh: rat(energy)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Lines) != 1 || b.Lines[0].Net != b.Net {
		t.Errorf("lines %+v, net %d", b.Lines, b.Net)
	}
	return b.Amount
}

func TestCost(t *testing.T) {
	tests := []struct {
		energy          string
		gross, net, vat int64
	}{
		{"0", 0, 0, 0},
		{"10", 330, 305, 25},     // 3.277 -> 3.30
		{"10.069", 330, 305, 25}, // 3.2996 -> 3.30
		{"10.0", 330, 305, 25},
		{"9.9", 325, 301, 24},        // 3.24423 -> 3.25 (3.24 is nearer 3.25 than 3.20)
		{"152.346", 4990, 4616, 374}, // 49.9238 -> 49.90
		{"0.07", 0, 0, 0},            // 0.0229 -> 0.00
		{"0.08", 5, 5, 0},            // 0.0262 -> 0.05
	}
	for _, tc := range tests {
		got := cost(t, tc.energy)
		want := Amount{Gross: tc.gross, Net: tc.net, VAT: tc.vat}
		if got != want {
			t.Errorf("Cost(%s) = %+v, want %+v", tc.energy, got, want)
		}
		if got.Gross%5 != 0 {
			t.Errorf("Cost(%s) gross %d not a multiple of 5 Rappen", tc.energy, got.Gross)
		}
	}
}

func TestFormat(t *testing.T) {
	for in, want := range map[int64]string{0: "0.00", 5: "0.05", 12345: "123.45", 123456789: "1'234'567.89", -150: "-1.50"} {
		if got := CHFGrouped(in); got != want {
			t.Errorf("CHFGrouped(%d) = %q, want %q", in, got, want)
		}
	}
	if got := CHF(123456789); got != "1234567.89" {
		t.Errorf("CHF = %q", got)
	}
}

func TestMonth(t *testing.T) {
	m, err := ParseMonth("2026-01")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Prev().String(); got != "2025-12" {
		t.Errorf("Prev = %s", got)
	}
	if _, err := ParseMonth("2026-13"); err == nil {
		t.Error("ParseMonth accepted month 13")
	}
	loc, _ := time.LoadLocation("Europe/Zurich")
	// 23:30 UTC on 31 October is already November in Zurich.
	if got := MonthOf(time.Date(2026, 10, 31, 23, 30, 0, 0, time.UTC), loc).String(); got != "2026-11" {
		t.Errorf("MonthOf = %s", got)
	}
	if got := m.End(loc).Sub(m.Start(loc)); got != 31*24*time.Hour {
		t.Errorf("January has %v", got)
	}
}

func TestSumByUserUsesLatestNameAndSkipsAnonymous(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	got := SumByUser([]Session{
		{ID: "1", UserID: "b", UserName: "Old Name", UserEmail: "old@example.com", EndedAt: t0, EnergyKWh: rat("1.5")},
		{ID: "2", UserID: "b", UserName: "New Name", UserEmail: "new@example.com", EndedAt: t0.Add(time.Hour), EnergyKWh: rat("2.25")},
		{ID: "3", UserID: "a", UserName: "Alice", EndedAt: t0, EnergyKWh: rat("1")},
		{ID: "4", UserID: "", EndedAt: t0, EnergyKWh: rat("100")},
	})
	if len(got) != 2 {
		t.Fatalf("got %d users", len(got))
	}
	if got[0].UserID != "a" || got[1].UserName != "New Name" || got[1].UserEmail != "new@example.com" {
		t.Errorf("unexpected users %+v", got)
	}
	if got[1].EnergyKWh.Cmp(rat("3.75")) != 0 {
		t.Errorf("energy = %s", got[1].EnergyKWh.FloatString(3))
	}
}

func TestYearlyPricesEachMonth(t *testing.T) {
	loc := time.UTC
	got, err := Yearly([]Session{
		{ID: "1", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 1, 5, 0, 0, 0, 0, loc), EnergyKWh: rat("10")},
		{ID: "2", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 1, 9, 0, 0, 0, 0, loc), EnergyKWh: rat("0.069")},
		{ID: "3", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, loc), EnergyKWh: rat("9.9")},
	}, nil, tariff, loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Months) != 2 {
		t.Fatalf("unexpected %+v", got)
	}
	u := got[0]
	if u.Months[0].Month.String() != "2026-01" || u.Months[1].Month.String() != "2026-03" {
		t.Errorf("months %v %v", u.Months[0].Month, u.Months[1].Month)
	}
	if u.TotalGross != 330+325 {
		t.Errorf("total = %d", u.TotalGross)
	}
	if u.TotalEnergy.Cmp(rat("19.969")) != 0 {
		t.Errorf("energy = %s", u.TotalEnergy.FloatString(3))
	}
}

func TestYearlyUsesRecordedInvoices(t *testing.T) {
	jan := Month{2026, time.January}
	got, err := Yearly([]Session{
		{ID: "1", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), EnergyKWh: rat("12")},
		{ID: "2", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 2, 5, 0, 0, 0, 0, time.UTC), EnergyKWh: rat("10")},
	}, []Recorded{{UserID: "u", Period: jan, EnergyKWh: rat("11"), Gross: 400}}, tariff, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	m := got[0].Months
	if m[0].EnergyKWh.Cmp(rat("11")) != 0 || m[0].Cost.Gross != 400 || m[1].Cost.Gross != 330 || got[0].TotalGross != 730 {
		t.Errorf("unexpected %+v", got[0])
	}
}

func TestDecimal(t *testing.T) {
	for in, want := range map[string]string{"1.2344999999": "1.2344999999", "15": "15", "0.5": "0.5", "1/3": "0.333333333333"} {
		if got := Decimal(rat(in)); got != want {
			t.Errorf("Decimal(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestBillSchedule(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Zurich")
	day := func(m time.Month, d int) time.Time { return time.Date(2027, m, d, 0, 0, 0, 0, loc) }
	tr := Tariff{VATPercent: rat("8.1"), Prices: []Price{
		{From: day(1, 1), PerKWh: rat("0.2574")},
		{From: day(4, 1), PerKWh: rat("0.2120")},
		{From: day(4, 15), PerKWh: rat("0.3000")},
	}}
	// March at the old price, April split at the 15th; 00:00 belongs to
	// the new price.
	b, err := tr.Bill([]Session{
		{ID: "a", EndedAt: day(4, 1).Add(-time.Second), EnergyKWh: rat("10")},
		{ID: "b", EndedAt: day(4, 1), EnergyKWh: rat("10")},
		{ID: "c", EndedAt: day(4, 20), EnergyKWh: rat("5.5")},
		{ID: "d", EndedAt: day(4, 15), EnergyKWh: rat("4.5")},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 2.574 + 2.12 + 3.00 = 7.694 -> 7.70
	if len(b.Lines) != 3 || b.Gross != 770 || b.EnergyKWh.Cmp(rat("30")) != 0 {
		t.Fatalf("bill %+v", b)
	}
	var net int64
	for _, l := range b.Lines {
		net += l.Net
	}
	if net != b.Net {
		t.Errorf("lines add up to %d, net is %d", net, b.Net)
	}
	if !b.Lines[1].Until.Equal(day(4, 15)) || !b.Lines[2].Until.IsZero() {
		t.Errorf("until %v %v", b.Lines[1].Until, b.Lines[2].Until)
	}
	if b.Lines[2].EnergyKWh.Cmp(rat("10")) != 0 {
		t.Errorf("energy at 0.30 = %s", b.Lines[2].EnergyKWh.FloatString(1))
	}
	if _, err := tr.Bill([]Session{{ID: "x", EndedAt: day(1, 1).Add(-time.Second), EnergyKWh: rat("1")}}); err == nil {
		t.Error("session before the first price: no error")
	}
}

func TestShare(t *testing.T) {
	tests := []struct {
		amount  int64
		weights []string
		want    []int64
	}{
		{0, []string{"0.012", "0.012"}, []int64{0, 0}},
		{5, []string{"1", "1"}, []int64{3, 2}},
		{100, []string{"1", "2", "1"}, []int64{25, 50, 25}},
		{10, []string{"1", "1", "1"}, []int64{4, 3, 3}},
	}
	for _, tc := range tests {
		ws := make([]*big.Rat, len(tc.weights))
		total := new(big.Rat)
		for i, w := range tc.weights {
			ws[i] = rat(w)
			total.Add(total, ws[i])
		}
		got, err := share(tc.amount, ws, total)
		if err != nil {
			t.Fatal(err)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("share(%d, %v) = %v, want %v", tc.amount, tc.weights, got, tc.want)
				break
			}
		}
	}
}

func TestReference(t *testing.T) {
	nov := Month{2026, time.November}
	// The examples of the README.
	for iban, want := range map[string]string{
		"CH4431999123000889012": "000000000000000000042026110",
		"CH5800791123000889012": "RF10000004202611",
	} {
		if got, err := Reference(iban, "", 4, nov); err != nil || got != want {
			t.Errorf("Reference(%s) = %q, %v, want %q", iban, got, err, want)
		}
	}
	if got, _ := Reference("CH4431999123000889012", "123", 4, nov); got[:3] != "123" || len(got) != 27 {
		t.Errorf("with prefix %q", got)
	}
	for _, tc := range []struct {
		prefix   string
		customer int64
	}{{"1a", 1}, {"", 0}, {"1234567890123456789", 12345678}} {
		if _, err := Reference("CH4431999123000889012", tc.prefix, tc.customer, nov); err == nil {
			t.Errorf("prefix %q customer %d: no error", tc.prefix, tc.customer)
		}
	}
}

func TestUnassigned(t *testing.T) {
	n, kwh := Unassigned([]Session{{UserID: "a", EnergyKWh: big.NewRat(5, 1)}, {EnergyKWh: big.NewRat(3, 2)}, {EnergyKWh: big.NewRat(1, 2)}})
	if n != 2 || kwh.Cmp(big.NewRat(2, 1)) != 0 {
		t.Errorf("Unassigned = %d, %v", n, kwh)
	}
}
