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

var tariff = Tariff{PricePerKWh: rat("0.3277"), VATPercent: rat("8.1")}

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
		got := tariff.Cost(rat(tc.energy))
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
	got := Yearly([]Session{
		{ID: "1", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 1, 5, 0, 0, 0, 0, loc), EnergyKWh: rat("10")},
		{ID: "2", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 1, 9, 0, 0, 0, 0, loc), EnergyKWh: rat("0.069")},
		{ID: "3", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, loc), EnergyKWh: rat("9.9")},
	}, nil, tariff, loc)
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
	got := Yearly([]Session{
		{ID: "1", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), EnergyKWh: rat("12")},
		{ID: "2", UserID: "u", UserName: "U", EndedAt: time.Date(2026, 2, 5, 0, 0, 0, 0, time.UTC), EnergyKWh: rat("10")},
	}, []Recorded{{UserID: "u", Period: jan, EnergyKWh: rat("11"), Gross: 400}}, tariff, time.UTC)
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
