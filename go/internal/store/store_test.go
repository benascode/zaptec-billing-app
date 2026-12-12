package store

import (
	"context"
	"errors"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/camt"
	"github.com/benascode/zaptec-billing-app/go/internal/zaptec"
)

// open connects to TEST_DATABASE_URL (a throw-away database). The test is
// skipped locally without it and fails in CI.
func open(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL not set")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, tbl := range []string{"charge_sessions", "invoices", "reports", "customers", "payments"} {
		if _, err := s.pool.Exec(ctx, "TRUNCATE "+tbl); err != nil {
			t.Fatal(err)
		}
	}
	// A second Open (schema already there) must work too.
	s2, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	s2.Close()
	return s
}

func rat(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }

func TestSessions(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	end := time.Date(2026, 11, 3, 21, 30, 0, 0, time.UTC)
	in := []zaptec.Session{
		{ID: "a", UserID: "u1", UserEmail: "a@example.com", UserName: "Anna", StartedAt: end.Add(-time.Hour), EndedAt: end, EnergyKWh: rat("12.3456789"), EnergyText: "12.3456789"},
		{ID: "b", UserID: "u1", EndedAt: end.Add(time.Hour), EnergyKWh: rat("1")},
		{ID: "running", UserID: "u1", EnergyKWh: rat("3")},
	}
	n, err := s.Upsert(ctx, in)
	if err != nil || n != 2 {
		t.Fatalf("upsert: %d, %v", n, err)
	}
	// Same data again: nothing changes; a correction is written.
	if n, _ := s.Upsert(ctx, in); n != 0 {
		t.Errorf("unchanged upsert wrote %d rows", n)
	}
	in[0].EnergyKWh, in[0].EnergyText = rat("12.5"), "12.5"
	if n, _ := s.Upsert(ctx, in[:1]); n != 1 {
		t.Errorf("correction wrote %d rows", n)
	}
	// Zaptec voids a session: it is removed.
	if n, _ := s.Upsert(ctx, []zaptec.Session{{ID: "b", Invalid: true}}); n != 1 {
		t.Errorf("void removed %d rows", n)
	}
	latest, err := s.LatestEnd(ctx, "")
	if err != nil || !latest.Equal(end) {
		t.Errorf("latest %v, %v", latest, err)
	}
	// Sessions of another installation have their own newest end.
	other := []zaptec.Session{{ID: "x", UserID: "u2", InstallationID: "inst-2", InstallationName: "Nord", EndedAt: end.Add(-time.Hour), EnergyKWh: rat("2")}}
	if n, err := s.Upsert(ctx, other); err != nil || n != 1 {
		t.Fatalf("upsert other: %d, %v", n, err)
	}
	if l, _ := s.LatestEnd(ctx, "inst-2"); !l.Equal(end.Add(-time.Hour)) {
		t.Errorf("latest inst-2 %v", l)
	}
	// Re-collected with its installation, an old session is updated.
	in[0].InstallationID = "inst-1"
	if n, _ := s.Upsert(ctx, in[:1]); n != 1 {
		t.Errorf("installation update wrote %d rows", n)
	}
	if l, _ := s.LatestEnd(ctx, ""); !l.IsZero() {
		t.Errorf("latest without installation %v", l)
	}
	all, err := s.Sessions(ctx, end.Add(-2*time.Hour), end.Add(time.Hour))
	if err != nil || len(all) != 2 || all[0].InstallationName != "Nord" || all[1].InstallationID != "inst-1" {
		t.Errorf("sessions with installation %+v, %v", all, err)
	}
	got, err := s.Sessions(ctx, end, end.Add(time.Hour))
	if err != nil || len(got) != 1 || got[0].EnergyKWh.Cmp(rat("12.5")) != 0 || got[0].UserEmail != "a@example.com" {
		t.Errorf("sessions %+v, %v", got, err)
	}
}

func TestRecords(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	p := billing.Month{Year: 2026, Month: time.November}
	u := billing.Usage{UserID: "u1", UserEmail: "a@example.com", EnergyKWh: rat("15")}
	if sent, err := s.InvoiceSent(ctx, "u1", p); err != nil || sent {
		t.Fatalf("before: %v %v", sent, err)
	}
	for range 2 {
		if err := s.MarkInvoiceSent(ctx, u, p, 490, "RF18539007547034"); err != nil {
			t.Fatal(err)
		}
	}
	if sent, _ := s.InvoiceSent(ctx, "u1", p); !sent {
		t.Error("invoice not recorded")
	}
	if sent, _ := s.InvoiceSent(ctx, "u1", p.Prev()); sent {
		t.Error("wrong period recorded")
	}
	rec, err := s.Invoiced(ctx, billing.Month{Year: 2026, Month: time.January}, billing.Month{Year: 2027, Month: time.January})
	if err != nil || len(rec) != 1 || rec[0].Period != p || rec[0].Gross != 490 || rec[0].EnergyKWh.Cmp(rat("15")) != 0 {
		t.Errorf("invoiced %+v, %v", rec, err)
	}
	var ref string
	if err := s.pool.QueryRow(ctx, `SELECT reference FROM invoices WHERE user_id = 'u1'`).Scan(&ref); err != nil || ref != "RF18539007547034" {
		t.Errorf("reference %q, %v", ref, err)
	}
	n1, err := s.CustomerNumber(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	n2, _ := s.CustomerNumber(ctx, "u2")
	again, _ := s.CustomerNumber(ctx, "u1")
	if n1 == n2 || again != n1 {
		t.Errorf("customer numbers u1 %d, u2 %d, u1 again %d", n1, n2, again)
	}
	unlock, err := s.Lock(ctx, "invoice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock(ctx, "invoice"); !errors.Is(err, ErrBusy) {
		t.Errorf("second lock: %v", err)
	}
	unlock()
	unlock2, err := s.Lock(ctx, "invoice")
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock2()
	if err := s.MarkReportSent(ctx, 2026); err != nil {
		t.Fatal(err)
	}
	if sent, _ := s.ReportSent(ctx, 2026); !sent {
		t.Error("report not recorded")
	}
}

func TestPayments(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	nov, dec := billing.Month{Year: 2026, Month: time.November}, billing.Month{Year: 2026, Month: time.December}
	for _, inv := range []struct {
		user  string
		p     billing.Month
		gross int64
		ref   string
	}{{"u1", nov, 400, "R1"}, {"u2", nov, 395, "R2"}, {"u3", nov, 500, "R3"}, {"u1", dec, 600, "R4"}, {"u4", nov, 100, ""}} {
		if err := s.MarkInvoiceSent(ctx, billing.Usage{UserID: inv.user, EnergyKWh: rat("1")}, inv.p, inv.gross, inv.ref); err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	ps := []camt.Payment{
		{ID: "a", Reference: "R1", Amount: 400, BookedOn: day}, // exact
		{ID: "b", Reference: "R2", Amount: 200, BookedOn: day}, // partly
		{ID: "c", Reference: "R3", Amount: 300, BookedOn: day}, // two payments, overpaid
		{ID: "d", Reference: "R3", Amount: 300, BookedOn: day},
		{ID: "e", Reference: "RX", Amount: 50, BookedOn: day, Debtor: "X"}, // no invoice
	}
	if n, err := s.AddPayments(ctx, ps); err != nil || n != 5 {
		t.Fatalf("add: %d, %v", n, err)
	}
	if n, err := s.AddPayments(ctx, ps); err != nil || n != 0 {
		t.Errorf("add again: %d, %v", n, err)
	}
	unpaid, err := s.Unpaid(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, x := range unpaid {
		got[x.Reference] = x.Paid
	}
	// R1 paid exactly, the invoice without reference is not tracked.
	if len(unpaid) != 3 || got["R2"] != 200 || got["R3"] != 600 || got["R4"] != 0 {
		t.Errorf("unpaid %+v", unpaid)
	}
	un, err := s.Unmatched(ctx)
	if err != nil || len(un) != 1 || un[0].ID != "e" || un[0].Debtor != "X" {
		t.Errorf("unmatched %+v, %v", un, err)
	}
	rec, err := s.Invoiced(ctx, nov, billing.Month{Year: 2027, Month: time.January})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rec {
		if r.UserID == "u3" && r.Paid != 600 || r.UserID == "u4" && (r.Paid != 0 || r.Reference != "") {
			t.Errorf("recorded %+v", r)
		}
	}
}
