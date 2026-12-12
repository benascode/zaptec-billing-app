package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/camt"
	"github.com/benascode/zaptec-billing-app/go/internal/config"
	"github.com/benascode/zaptec-billing-app/go/internal/mail"
	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
	"github.com/benascode/zaptec-billing-app/go/internal/store"
	"github.com/benascode/zaptec-billing-app/go/internal/zaptec"
)

type fakeAPI struct {
	sessions []zaptec.Session // InstallationID empty: belongs to every installation
	calls    [][2]time.Time
	insts    []string // installation of each call
	err      error
	failInst string // installation whose calls fail
}

func (f *fakeAPI) ArchivedSessions(_ context.Context, inst string, from, to time.Time) ([]zaptec.Session, error) {
	f.calls = append(f.calls, [2]time.Time{from, to})
	f.insts = append(f.insts, inst)
	if f.err != nil {
		return nil, f.err
	}
	if inst == f.failInst {
		return nil, errors.New("installation down")
	}
	var out []zaptec.Session
	for _, s := range f.sessions {
		if !s.EndedAt.Before(from) && s.EndedAt.Before(to) && (s.InstallationID == "" || s.InstallationID == inst) {
			if s.InstallationID == "" {
				s.InstallationID = inst
			}
			out = append(out, s)
		}
	}
	return out, nil
}

type fakeStore struct {
	sessions map[string]zaptec.Session
	invoices map[string]bool
	reports  map[int]bool
	recorded []billing.Recorded
	locked   bool
	refs     map[string]string // user+period -> reference
	numbers  map[string]int64
	payments []camt.Payment
	unpaid   []store.InvoiceStatus
}

func newStore() *fakeStore {
	return &fakeStore{sessions: map[string]zaptec.Session{}, invoices: map[string]bool{}, reports: map[int]bool{},
		refs: map[string]string{}, numbers: map[string]int64{}}
}

func (s *fakeStore) LatestEnd(_ context.Context, inst string) (time.Time, error) {
	var t time.Time
	for _, x := range s.sessions {
		if x.InstallationID == inst && x.EndedAt.After(t) {
			t = x.EndedAt
		}
	}
	return t, nil
}

func (s *fakeStore) Upsert(_ context.Context, xs []zaptec.Session) (int, error) {
	for _, x := range xs {
		s.sessions[x.ID] = x
	}
	return len(xs), nil
}

func (s *fakeStore) Sessions(_ context.Context, from, to time.Time) ([]billing.Session, error) {
	var out []billing.Session
	for _, x := range s.sessions {
		if !x.EndedAt.Before(from) && x.EndedAt.Before(to) {
			out = append(out, billing.Session{ID: x.ID, UserID: x.UserID, UserName: x.UserName, UserEmail: x.UserEmail, EndedAt: x.EndedAt, EnergyKWh: x.EnergyKWh})
		}
	}
	return out, nil
}

func (s *fakeStore) InvoiceSent(_ context.Context, u string, p billing.Month) (bool, error) {
	return s.invoices[u+p.String()], nil
}

func (s *fakeStore) MarkInvoiceSent(_ context.Context, u billing.Usage, p billing.Month, _ int64, ref string) error {
	s.invoices[u.UserID+p.String()] = true
	s.refs[u.UserID+p.String()] = ref
	return nil
}

func (s *fakeStore) AddPayments(_ context.Context, ps []camt.Payment) (int, error) {
	s.payments = append(s.payments, ps...)
	return len(ps), nil
}

func (s *fakeStore) Unpaid(context.Context) ([]store.InvoiceStatus, error) { return s.unpaid, nil }

func (s *fakeStore) Unmatched(context.Context) ([]camt.Payment, error) { return s.payments, nil }

func (s *fakeStore) CustomerNumber(_ context.Context, user string) (int64, error) {
	if s.numbers[user] == 0 {
		s.numbers[user] = int64(len(s.numbers) + 1)
	}
	return s.numbers[user], nil
}

func (s *fakeStore) Invoiced(context.Context, billing.Month, billing.Month) ([]billing.Recorded, error) {
	return s.recorded, nil
}

func (s *fakeStore) Lock(context.Context, string) (func(), error) {
	if s.locked {
		return nil, errors.New("busy")
	}
	s.locked = true
	return func() { s.locked = false }, nil
}

func (s *fakeStore) LockWait(context.Context, string) (func(), error) { return func() {}, nil }

func (s *fakeStore) ReportSent(_ context.Context, y int) (bool, error) { return s.reports[y], nil }
func (s *fakeStore) MarkReportSent(_ context.Context, y int) error     { s.reports[y] = true; return nil }

type fakeMail struct {
	sent []mail.Message
	fail map[string]bool
}

func (m *fakeMail) Send(_ context.Context, msg mail.Message) error {
	if m.fail[msg.To[0]] {
		return errors.New("smtp down")
	}
	m.sent = append(m.sent, msg)
	return nil
}

func testConfig(t *testing.T, extra map[string]string) *config.Config {
	t.Helper()
	m := map[string]string{
		"ZAPTEC_USERNAME": "u", "ZAPTEC_PASSWORD": "p", "ZAPTEC_INSTALLATION_ID": "inst",
		"SMTP_HOST": "smtp.example.com", "SMTP_USERNAME": "b@example.com", "SMTP_PASSWORD": "pw", "MAIL_FROM": "b@example.com",
		"TARIFF_CHF_PER_KWH": "0.3277", "VAT_PERCENT": "8.1", "TARIFF_NAME": "Hochtarif",
		"CREDITOR_NAME": "Robert Schneider AG", "CREDITOR_STREET": "Rue du Lac", "CREDITOR_BUILDING_NUMBER": "1268",
		"CREDITOR_POSTCODE": "2501", "CREDITOR_TOWN": "Biel", "CREDITOR_IBAN": "CH4431999123000889012",
		"DEBTOR_STREET": "Grosse Marktgasse", "DEBTOR_BUILDING_NUMBER": "28", "DEBTOR_POSTCODE": "9400", "DEBTOR_TOWN": "Rorschach",
		"INVOICE_PLACE": "Biel", "REPORT_TO": "admin@example.com",
	}
	for k, v := range extra {
		m[k] = v
	}
	c, err := config.LoadFrom(func(k string) (string, bool) { v, ok := m[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func rat(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }

func zurich(y int, m time.Month, d, h int) time.Time {
	loc, _ := time.LoadLocation("Europe/Zurich")
	return time.Date(y, m, d, h, 0, 0, 0, loc)
}

func fixture() []zaptec.Session {
	return []zaptec.Session{
		{ID: "1", UserID: "anna", UserName: "Anna Muster", UserEmail: "anna@example.com", EndedAt: zurich(2026, 11, 3, 20), EnergyKWh: rat("10")},
		{ID: "2", UserID: "anna", UserName: "Anna Muster", UserEmail: "anna@example.com", EndedAt: zurich(2026, 11, 30, 23), EnergyKWh: rat("5")},
		{ID: "3", UserID: "beat", UserName: "Beat Beispiel", UserEmail: "beat@example.com", EndedAt: zurich(2026, 11, 15, 8), EnergyKWh: rat("9.9")},
		{ID: "4", UserID: "carla", UserName: "Carla", UserEmail: "", EndedAt: zurich(2026, 11, 15, 8), EnergyKWh: rat("3")},
		// December and October are outside the period.
		{ID: "5", UserID: "anna", UserName: "Anna Muster", UserEmail: "anna@example.com", EndedAt: zurich(2026, 12, 1, 0), EnergyKWh: rat("50")},
		{ID: "6", UserID: "beat", UserName: "Beat Beispiel", UserEmail: "beat@example.com", EndedAt: zurich(2026, 10, 31, 23), EnergyKWh: rat("50")},
	}
}

func newApp(t *testing.T, extra map[string]string) (*App, *fakeAPI, *fakeStore, *fakeMail) {
	api := &fakeAPI{sessions: fixture()}
	st := newStore()
	m := &fakeMail{fail: map[string]bool{}}
	a := &App{Cfg: testConfig(t, extra), Zaptec: api, Store: st, Mail: m,
		Now: func() time.Time { return zurich(2026, 12, 1, 6) },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return a, api, st, m
}

var november = billing.Month{Year: 2026, Month: time.November}

func TestInvoiceSendsOncePerUser(t *testing.T) {
	a, _, st, m := newApp(t, nil)
	err := a.Invoice(context.Background(), november)
	// Carla has no e-mail address: reported as an error, the others are sent.
	if err == nil || !strings.Contains(err.Error(), "carla") {
		t.Fatalf("err = %v", err)
	}
	if len(m.sent) != 2 {
		t.Fatalf("sent %d mails", len(m.sent))
	}
	anna := m.sent[0]
	if anna.To[0] != "anna@example.com" || !strings.Contains(anna.Body, "15.00 kWh") || !strings.Contains(anna.Body, "CHF 4.90") {
		t.Errorf("mail to anna: %+v", anna)
	}
	if !strings.HasPrefix(anna.Attachments[0].Name, "Rechnung-2026-11-Anna_Muster-") || string(anna.Attachments[0].Data[:5]) != "%PDF-" {
		t.Errorf("attachment %s", anna.Attachments[0].Name)
	}
	if !st.invoices["anna2026-11"] || !st.invoices["beat2026-11"] {
		t.Errorf("not recorded: %v", st.invoices)
	}

	// A second run sends nothing again.
	_ = a.Invoice(context.Background(), november)
	if len(m.sent) != 2 {
		t.Errorf("second run sent %d mails in total", len(m.sent))
	}
}

func TestInvoiceRetriesFailedMail(t *testing.T) {
	a, _, st, m := newApp(t, nil)
	m.fail["beat@example.com"] = true
	if err := a.Invoice(context.Background(), november); err == nil {
		t.Fatal("no error")
	}
	if st.invoices["beat2026-11"] {
		t.Error("failed invoice recorded as sent")
	}
	m.fail = nil
	_ = a.Invoice(context.Background(), november)
	if !st.invoices["beat2026-11"] || len(m.sent) != 2 {
		t.Errorf("retry: recorded %v, %d mails", st.invoices, len(m.sent))
	}
}

func TestInvoiceDryRunRecordsNothing(t *testing.T) {
	a, _, st, m := newApp(t, map[string]string{"DRY_RUN": "true"})
	_ = a.Invoice(context.Background(), november)
	if len(m.sent) != 2 || len(st.invoices) != 0 {
		t.Errorf("dry run: %d mails, records %v", len(m.sent), st.invoices)
	}
}

func TestInvoiceStopsWhenCollectFails(t *testing.T) {
	a, api, _, m := newApp(t, nil)
	api.err = errors.New("api down")
	if err := a.Invoice(context.Background(), november); err == nil || !strings.Contains(err.Error(), "api down") {
		t.Fatalf("err = %v", err)
	}
	if len(m.sent) != 0 {
		t.Error("invoices sent without fresh data")
	}
}

func TestCollectWindows(t *testing.T) {
	a, api, st, _ := newApp(t, map[string]string{"ZAPTEC_HISTORY_MONTHS": "2"})
	if err := a.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	// First run: from 1 October (two months before December) to now.
	if first := api.calls[0][0]; !first.Equal(zurich(2026, 10, 1, 0)) {
		t.Errorf("first window starts %v", first)
	}
	last := api.calls[len(api.calls)-1][1]
	if !last.Equal(a.now()) {
		t.Errorf("last window ends %v", last)
	}
	for i := 1; i < len(api.calls); i++ {
		if !api.calls[i][0].Equal(api.calls[i-1][1]) {
			t.Errorf("gap between windows %d and %d", i-1, i)
		}
	}
	if len(st.sessions) != 6 {
		t.Errorf("stored %d sessions", len(st.sessions))
	}
	// Next run starts one overlap before the newest session.
	api.calls = nil
	_ = a.Collect(context.Background())
	if want := zurich(2026, 12, 1, 0).Add(-overlap); !api.calls[0][0].Equal(want) {
		t.Errorf("second run starts %v, want %v", api.calls[0][0], want)
	}
}

func TestReport(t *testing.T) {
	a, _, st, m := newApp(t, nil)
	a.Now = func() time.Time { return zurich(2027, 1, 1, 7) }
	if err := a.Report(context.Background(), 2026); err != nil {
		t.Fatal(err)
	}
	if len(m.sent) != 1 {
		t.Fatalf("sent %d", len(m.sent))
	}
	r := m.sent[0]
	if len(r.To) != 1 || r.To[0] != "admin@example.com" || len(r.Cc) != 0 {
		t.Errorf("recipients %v cc %v", r.To, r.Cc)
	}
	if !st.reports[2026] {
		t.Error("report not recorded")
	}
	_ = a.Report(context.Background(), 2026)
	if len(m.sent) != 1 {
		t.Error("report sent twice")
	}
}

func TestSchedule(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Zurich")
	at := config.Clock{Hour: 6}
	tests := []struct{ now, want time.Time }{
		{zurich(2026, 11, 15, 12), zurich(2026, 12, 1, 6)},
		{zurich(2026, 12, 1, 5), zurich(2026, 12, 1, 6)},
		{zurich(2026, 12, 1, 6), zurich(2027, 1, 1, 6)},
		{zurich(2026, 12, 31, 23), zurich(2027, 1, 1, 6)},
	}
	for _, tc := range tests {
		if got := NextMonthly(tc.now, loc, 1, at); !got.Equal(tc.want) {
			t.Errorf("NextMonthly(%v) = %v, want %v", tc.now, got, tc.want)
		}
	}
	if got := NextYearly(zurich(2026, 1, 1, 6), loc, at); !got.Equal(zurich(2027, 1, 1, 6)) {
		t.Errorf("NextYearly = %v", got)
	}
	if got := NextYearly(zurich(2026, 1, 1, 5), loc, at); !got.Equal(zurich(2026, 1, 1, 6)) {
		t.Errorf("NextYearly = %v", got)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	a, api, _, _ := newApp(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(api.calls) == 0 {
		t.Error("run did not collect on start")
	}
}

func TestCheck(t *testing.T) {
	a, api, _, _ := newApp(t, nil)
	if err := a.Check(context.Background()); err != nil || len(api.calls) != 1 {
		t.Fatalf("check: %v, %d calls", err, len(api.calls))
	}
	api.err = errors.New("401")
	if err := a.Check(context.Background()); err == nil {
		t.Error("check passed with a failing API")
	}
	a.Cfg.Report.To = ""
	if err := a.Check(context.Background()); err == nil {
		t.Error("check passed without REPORT_TO")
	}
}

func TestInvoiceContinuesAfterRenderFailure(t *testing.T) {
	a, api, _, m := newApp(t, nil)
	api.sessions[0].UserName = strings.Repeat("x", 71) // too long for the QR-bill
	api.sessions[1].UserName = api.sessions[0].UserName
	err := a.Invoice(context.Background(), november)
	if err == nil || !strings.Contains(err.Error(), "anna") {
		t.Fatalf("err = %v", err)
	}
	if len(m.sent) != 1 || m.sent[0].To[0] != "beat@example.com" {
		t.Errorf("sent %+v", m.sent)
	}
}

func TestInvoiceRefusesParallelRun(t *testing.T) {
	a, _, st, m := newApp(t, nil)
	st.locked = true
	if err := a.Invoice(context.Background(), november); err == nil || len(m.sent) != 0 {
		t.Errorf("parallel run: %v, %d mails", err, len(m.sent))
	}
}

func TestReportUsesInvoicedAmounts(t *testing.T) {
	a, _, st, m := newApp(t, map[string]string{"DRY_RUN": "true"})
	a.Now = func() time.Time { return zurich(2027, 1, 1, 7) }
	// Anna was billed 15 kWh / CHF 4.90 in November; the tariff changed since.
	a.Cfg.Billing.Tariff = billing.Tariff{Prices: []billing.Price{{PerKWh: rat("1")}}, VATPercent: rat("8.1")}
	st.recorded = []billing.Recorded{{UserID: "anna", Period: november, EnergyKWh: rat("14"), Gross: 490}}
	if err := a.Report(context.Background(), 2026); err != nil {
		t.Fatal(err)
	}
	// Anna: 14 kWh invoiced in November (instead of 15 measured) + 50 in
	// December; Beat: 9.9 + 50; Carla: 3.
	if !strings.Contains(m.sent[0].Body, "3 Nutzer, 126.9 kWh") {
		t.Errorf("body %q", m.sent[0].Body)
	}
}

func TestCollectReachesBackForOldPeriods(t *testing.T) {
	a, api, st, _ := newApp(t, nil)
	st.sessions["x"] = zaptec.Session{ID: "x", EndedAt: zurich(2026, 12, 1, 0), EnergyKWh: rat("1")}
	old := billing.Month{Year: 2025, Month: time.March}
	_ = a.Invoice(context.Background(), old)
	if first := api.calls[0][0]; !first.Equal(old.Start(a.Cfg.Location)) {
		t.Errorf("collect started %v, want %v", first, old.Start(a.Cfg.Location))
	}
}

func TestInvoiceUsesTariffSchedule(t *testing.T) {
	// The price changes on 15 November: Anna's sessions of the 3rd and
	// 30th fall into different prices, Beat's session of the 15th into the
	// new one. A session before the first price is not billed.
	a, _, st, m := newApp(t, map[string]string{
		"TARIFF_CHF_PER_KWH": "",
		"TARIFF_SCHEDULE":    "2026-11-02=0.20,2026-11-15=0.40",
	})
	if err := a.Invoice(context.Background(), november); err == nil {
		t.Fatal("carla has no e-mail: want an error")
	}
	if len(m.sent) != 2 {
		t.Fatalf("%d mails", len(m.sent))
	}
	// Anna 10 * 0.20 + 5 * 0.40 = 4.00; Beat 9.9 * 0.40 = 3.96 -> 3.95.
	for i, want := range []string{"15.00 kWh, CHF 4.00", "9.90 kWh, CHF 3.95"} {
		if !strings.Contains(m.sent[i].Body, want) {
			t.Errorf("mail %d: body %q, want %q", i, m.sent[i].Body, want)
		}
	}
	if !st.invoices["anna2026-11"] {
		t.Errorf("recorded %v", st.invoices)
	}

	b, _, _, _ := newApp(t, map[string]string{"TARIFF_CHF_PER_KWH": "", "TARIFF_SCHEDULE": "2026-11-10=0.20"})
	if err := b.Invoice(context.Background(), november); err == nil || !strings.Contains(err.Error(), "anna") {
		t.Errorf("session before the first price: %v", err)
	}
}

func TestInvoiceReferences(t *testing.T) {
	// QR-IBAN: QR reference with prefix, customer number and period.
	a, _, st, _ := newApp(t, map[string]string{"PAYMENT_REFERENCE_PREFIX": "12"})
	_ = a.Invoice(context.Background(), november)
	anna, beat := st.refs["anna2026-11"], st.refs["beat2026-11"]
	if len(anna) != 27 || anna[:2] != "12" || anna[20:26] != "202611" || anna == beat {
		t.Errorf("QR references %q %q", anna, beat)
	}
	if err := qrbill.ValidateQRReference(anna); err != nil {
		t.Error(err)
	}
	// IBAN: creditor reference.
	b, _, st, _ := newApp(t, map[string]string{"CREDITOR_IBAN": "CH5800791123000889012"})
	_ = b.Invoice(context.Background(), november)
	if ref := st.refs["anna2026-11"]; !strings.HasPrefix(ref, "RF") || !strings.HasSuffix(ref, "000001202611") {
		t.Errorf("creditor reference %q", ref)
	} else if err := qrbill.ValidateCreditorReference(ref); err != nil {
		t.Error(err)
	}
}

func TestImportPayments(t *testing.T) {
	a, _, st, _ := newApp(t, nil)
	f, err := os.Open("../camt/testdata/camt054.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	res, added, err := a.ImportPayments(context.Background(), f)
	if err != nil || added != 2 || len(res.Skipped) != 2 || len(st.payments) != 2 {
		t.Errorf("import: %d new, %d skipped, %v", added, len(res.Skipped), err)
	}
	if _, _, err := a.ImportPayments(context.Background(), strings.NewReader("<x/>")); err == nil {
		t.Error("not a camt file: no error")
	}
	st.unpaid = []store.InvoiceStatus{{UserID: "anna"}}
	unpaid, unmatched, err := a.OpenItems(context.Background())
	if err != nil || len(unpaid) != 1 || len(unmatched) != 2 {
		t.Errorf("open items %v %v %v", unpaid, unmatched, err)
	}
}

func TestReportShowsOpenAmount(t *testing.T) {
	a, _, st, m := newApp(t, map[string]string{"DRY_RUN": "true"})
	a.Now = func() time.Time { return zurich(2027, 1, 1, 7) }
	st.recorded = []billing.Recorded{{UserID: "anna", Period: november, EnergyKWh: rat("15"), Gross: 490, Reference: "RF10000004202611", Paid: 200}}
	if err := a.Report(context.Background(), 2026); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.sent[0].Body, "Noch nicht bezahlt: CHF 2.90.") {
		t.Errorf("body %q", m.sent[0].Body)
	}
}

func TestCollectSeveralInstallations(t *testing.T) {
	a, api, st, _ := newApp(t, map[string]string{"ZAPTEC_INSTALLATION_ID": "", "ZAPTEC_INSTALLATION_IDS": "inst-a, inst-b", "ZAPTEC_HISTORY_MONTHS": "1"})
	api.sessions = []zaptec.Session{
		{ID: "a1", UserID: "anna", InstallationID: "inst-a", EndedAt: zurich(2026, 11, 20, 8), EnergyKWh: rat("1")},
		{ID: "b1", UserID: "anna", InstallationID: "inst-b", EndedAt: zurich(2026, 11, 3, 8), EnergyKWh: rat("2")},
	}
	if err := a.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(st.sessions) != 2 || !slices.Contains(api.insts, "inst-a") || !slices.Contains(api.insts, "inst-b") {
		t.Fatalf("stored %d, calls for %v", len(st.sessions), api.insts)
	}
	// Each installation continues from its own newest session.
	api.calls, api.insts = nil, nil
	_ = a.Collect(context.Background())
	for i, inst := range api.insts {
		if i > 0 && api.insts[i-1] == inst {
			continue
		}
		want := zurich(2026, 11, 20, 8).Add(-overlap)
		if inst == "inst-b" {
			want = zurich(2026, 11, 3, 8).Add(-overlap)
		}
		if !api.calls[i][0].Equal(want) {
			t.Errorf("%s starts %v, want %v", inst, api.calls[i][0], want)
		}
	}
	if err := a.Check(context.Background()); err != nil || len(api.insts) == 0 {
		t.Errorf("check: %v", err)
	}
}

func TestInvoiceInUserLanguage(t *testing.T) {
	a, _, _, m := newApp(t, map[string]string{"USER_LANGUAGES": "beat@example.com=fr"})
	_ = a.Invoice(context.Background(), november)
	for _, msg := range m.sent {
		switch msg.To[0] {
		case "beat@example.com":
			if msg.Subject != "Facture borne de recharge novembre 2026" || !strings.HasPrefix(msg.Body, "Bonjour Beat Beispiel") ||
				!strings.HasPrefix(msg.Attachments[0].Name, "Facture-2026-11-") {
				t.Errorf("French mail %q / %q / %q", msg.Subject, msg.Body, msg.Attachments[0].Name)
			}
		case "anna@example.com":
			if msg.Subject != "Rechnung Ladestation November 2026" || !strings.HasPrefix(msg.Body, "Guten Tag Anna Muster") {
				t.Errorf("German mail %q / %q", msg.Subject, msg.Body)
			}
		}
	}
}

func TestImportPaymentsChecksAccount(t *testing.T) {
	data, err := os.ReadFile("../camt/testdata/camt054.xml")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(string(data), "<Ntfctn>", "<Ntfctn><Acct><Id><IBAN>CH56 0483 5012 3456 7800 9</IBAN></Id></Acct>", 1)
	// A file that names no IBAN is not trusted once an account is checked.
	a, _, _, _ := newApp(t, map[string]string{"PAYMENT_ACCOUNT_IBAN": "CH5604835012345678009"})
	if res, _, err := a.ImportPayments(context.Background(), strings.NewReader(string(data))); err != nil || len(res.Payments) != 0 {
		t.Errorf("file without account: %d payments, %v", len(res.Payments), err)
	}
	for account, want := range map[string]int{"CH5604835012345678009": 2, "CH93 0076 2011 6238 5295 7": 0} {
		a, _, _, _ := newApp(t, map[string]string{"PAYMENT_ACCOUNT_IBAN": account})
		res, _, err := a.ImportPayments(context.Background(), strings.NewReader(doc))
		if err != nil || len(res.Payments) != want {
			t.Errorf("%s: %d payments, %v", account, len(res.Payments), err)
		}
		if want == 0 && !strings.Contains(strings.Join(res.Skipped, "\n"), "booked on another account (CH56 0483 5012 3456 7800 9)") {
			t.Errorf("skipped %q", res.Skipped)
		}
	}
}

func TestCollectContinuesAfterFailedInstallation(t *testing.T) {
	a, api, st, _ := newApp(t, map[string]string{"ZAPTEC_INSTALLATION_ID": "", "ZAPTEC_INSTALLATION_IDS": "inst-a, inst-b", "ZAPTEC_HISTORY_MONTHS": "1"})
	api.failInst = "inst-a"
	api.sessions = []zaptec.Session{{ID: "b1", UserID: "anna", InstallationID: "inst-b", EndedAt: zurich(2026, 11, 3, 8), EnergyKWh: rat("2")}}
	err := a.Collect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "installation inst-a") || strings.Contains(err.Error(), "inst-b") {
		t.Errorf("err = %v", err)
	}
	if len(st.sessions) != 1 {
		t.Errorf("inst-b not collected: %d sessions", len(st.sessions))
	}
}

func TestSessionsWithoutUserAreReported(t *testing.T) {
	a, api, st, m := newApp(t, map[string]string{"DRY_RUN": "true"})
	var logs strings.Builder
	a.Log = slog.New(slog.NewTextHandler(&logs, nil))
	api.sessions = []zaptec.Session{
		{ID: "x1", EndedAt: zurich(2026, 11, 5, 8), EnergyKWh: rat("7.5")},
		{ID: "x2", EndedAt: zurich(2026, 11, 6, 8), EnergyKWh: rat("2.5")},
	}
	if err := a.Invoice(context.Background(), november); err != nil {
		t.Fatal(err)
	}
	if len(st.sessions) != 2 || !strings.Contains(logs.String(), "sessions without a Zaptec user") ||
		!strings.Contains(logs.String(), "sessions=2 kwh=10.00") {
		t.Errorf("invoice log %q", logs.String())
	}
	a.Now = func() time.Time { return zurich(2027, 1, 1, 7) }
	if err := a.Report(context.Background(), 2026); err != nil {
		t.Fatal(err)
	}
	if body := m.sent[len(m.sent)-1].Body; !strings.Contains(body, "Ladungen ohne Zaptec-Benutzer (nicht verrechnet): 2 mit 10.0 kWh.") {
		t.Errorf("report body %q", body)
	}
	logs.Reset()
	a.Now = func() time.Time { return zurich(2026, 12, 1, 7) }
	api.sessions = append(api.sessions, zaptec.Session{ID: "v1", EndedAt: zurich(2026, 11, 7, 8), Invalid: true})
	if err := a.Check(context.Background()); err != nil || !strings.Contains(logs.String(), "sessions without a Zaptec user") {
		t.Errorf("check: %v, log %q", err, logs.String())
	}
}
