// Package app implements the commands: collect the charge history,
// send the monthly invoices and the annual report, and run all three on a
// schedule.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/camt"
	"github.com/benascode/zaptec-billing-app/go/internal/config"
	"github.com/benascode/zaptec-billing-app/go/internal/document"
	"github.com/benascode/zaptec-billing-app/go/internal/mail"
	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
	"github.com/benascode/zaptec-billing-app/go/internal/store"
	"github.com/benascode/zaptec-billing-app/go/internal/zaptec"
)

// History is the Zaptec API.
type History interface {
	ArchivedSessions(ctx context.Context, installationID string, from, to time.Time) ([]zaptec.Session, error)
}

// Store is the database.
type Store interface {
	LatestEnd(ctx context.Context, installationID string) (time.Time, error)
	Upsert(ctx context.Context, sessions []zaptec.Session) (int, error)
	Sessions(ctx context.Context, from, to time.Time) ([]billing.Session, error)
	InvoiceSent(ctx context.Context, userID string, period billing.Month) (bool, error)
	MarkInvoiceSent(ctx context.Context, u billing.Usage, period billing.Month, gross int64, reference string) error
	CustomerNumber(ctx context.Context, userID string) (int64, error)
	AddPayments(ctx context.Context, payments []camt.Payment) (int, error)
	Unpaid(ctx context.Context) ([]store.InvoiceStatus, error)
	Unmatched(ctx context.Context) ([]camt.Payment, error)
	ReportSent(ctx context.Context, year int) (bool, error)
	MarkReportSent(ctx context.Context, year int) error
	Invoiced(ctx context.Context, from, to billing.Month) ([]billing.Recorded, error)
	Lock(ctx context.Context, name string) (func(), error)
	LockWait(ctx context.Context, name string) (func(), error)
}

// App wires configuration, API, database and mail together.
type App struct {
	Cfg    *config.Config
	Zaptec History
	Store  Store
	Mail   mail.Sender
	Now    func() time.Time
	Log    *slog.Logger
}

// overlap is how far back each collect run re-reads already stored
// sessions, so late corrections in the Zaptec cloud are picked up.
const overlap = 31 * 24 * time.Hour

// window is the largest time span requested from the API at once.
const window = 31 * 24 * time.Hour

func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *App) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

// Collect copies the completed sessions from the Zaptec API into the
// database. The first run reads ZAPTEC_HISTORY_MONTHS back; later runs
// start one month before the newest stored session.
func (a *App) Collect(ctx context.Context) error {
	return a.collect(ctx, time.Time{})
}

// collect is Collect, reading at least back to since (if set), so an
// invoice or report for an older period works on complete data.
func (a *App) collect(ctx context.Context, since time.Time) error {
	if err := a.Cfg.NeedZaptec(); err != nil {
		return err
	}
	// One collect at a time: a slower parallel fetch could otherwise
	// re-insert a session another run just removed as voided.
	unlock, err := a.Store.LockWait(ctx, "collect")
	if err != nil {
		return err
	}
	defer unlock()
	// Every installation is tried, so one that fails does not hold up the
	// others; the error names all that failed.
	var errs []error
	for _, id := range a.Cfg.Zaptec.InstallationIDs {
		if err := a.collectInstallation(ctx, id, since); err != nil {
			errs = append(errs, fmt.Errorf("installation %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// collectInstallation fetches one installation from one month before its
// newest stored session (ZAPTEC_HISTORY_MONTHS back if it has none), or
// from since if that is earlier.
func (a *App) collectInstallation(ctx context.Context, id string, since time.Time) error {
	now := a.now()
	latest, err := a.Store.LatestEnd(ctx, id)
	if err != nil {
		return fmt.Errorf("read newest session: %w", err)
	}
	var from time.Time
	if latest.IsZero() {
		start := billing.MonthOf(now, a.Cfg.Location)
		from = start.Start(a.Cfg.Location).AddDate(0, -a.Cfg.Zaptec.HistoryMonths, 0)
	} else {
		from = latest.Add(-overlap)
	}
	if !since.IsZero() && since.Before(from) {
		from = since
	}
	fetched, written := 0, 0
	for start := from; start.Before(now); start = start.Add(window) {
		end := start.Add(window)
		if end.After(now) {
			end = now
		}
		sessions, err := a.Zaptec.ArchivedSessions(ctx, id, start, end)
		if err != nil {
			return err
		}
		n, err := a.Store.Upsert(ctx, sessions)
		if err != nil {
			return err
		}
		fetched += len(sessions)
		written += n
	}
	a.log().Info("charge history collected", "installation", id, "from", from.Format(time.RFC3339), "sessions", fetched, "written", written)
	return nil
}

// Check validates the settings of all commands, the database connection
// (done when the store was opened) and the Zaptec login, without sending
// anything. The deploy workflows run it as a smoke test.
func (a *App) Check(ctx context.Context) error {
	for _, need := range []func() error{a.Cfg.NeedZaptec, a.Cfg.NeedInvoice, a.Cfg.NeedReport} {
		if err := need(); err != nil {
			return err
		}
	}
	now := a.now()
	unassigned := 0
	for _, id := range a.Cfg.Zaptec.InstallationIDs {
		got, err := a.Zaptec.ArchivedSessions(ctx, id, now.AddDate(0, 0, -31), now)
		if err != nil {
			return fmt.Errorf("installation %s: %w", id, err)
		}
		for _, s := range got {
			if !s.Invalid && s.UserID == "" {
				unassigned++
			}
		}
	}
	if unassigned > 0 {
		// No figures: this log ends up in the deploy job output.
		a.log().Warn("sessions without a Zaptec user in the last 31 days are not billed; check the authentication of the charging station")
	}
	a.log().Info("check passed: settings complete, database and Zaptec API reachable")
	return nil
}

// Invoice sends one invoice per user for period. Users who already got
// theirs (recorded in the database) are skipped, so a repeated run only
// sends what is missing. The charge history is collected first.
func (a *App) Invoice(ctx context.Context, period billing.Month) error {
	if err := a.Cfg.NeedInvoice(); err != nil {
		return err
	}
	loc := a.Cfg.Location
	unlock, err := a.Store.Lock(ctx, "invoice")
	if err != nil {
		return err
	}
	defer unlock()
	if err := a.collect(ctx, period.Start(loc)); err != nil {
		return fmt.Errorf("collect before invoicing: %w", err)
	}
	sessions, err := a.Store.Sessions(ctx, period.Start(loc), period.End(loc))
	if err != nil {
		return fmt.Errorf("read sessions: %w", err)
	}
	a.warnUnassigned(sessions, period.String())
	b := a.Cfg.Billing
	var failed []string
	sent := 0
	for _, u := range billing.SumByUser(sessions) {
		l := a.log().With("period", period.String(), "user", u.UserID)
		// Checked before pricing: a sent invoice stays as it is even if
		// the price list changed since.
		done, err := a.Store.InvoiceSent(ctx, u.UserID, period)
		if err != nil {
			return fmt.Errorf("read invoice record: %w", err)
		}
		if done && !a.Cfg.DryRun {
			l.Info("invoice already sent")
			continue
		}
		bill, err := b.Tariff.Bill(u.Sessions)
		if err != nil {
			l.Error("invoice not priced", "error", err)
			failed = append(failed, u.UserID)
			continue
		}
		if bill.Gross == 0 {
			l.Info("nothing to bill")
			continue
		}
		if u.UserEmail == "" {
			l.Warn("user has no e-mail address in Zaptec, no invoice sent")
			failed = append(failed, u.UserID)
			continue
		}
		customer, err := a.Store.CustomerNumber(ctx, u.UserID)
		if err != nil {
			return fmt.Errorf("read customer number: %w", err)
		}
		ref, err := billing.Reference(b.IBAN, b.ReferencePrefix, customer, period)
		if err != nil {
			l.Error("no payment reference", "error", err)
			failed = append(failed, u.UserID)
			continue
		}
		debtor := b.Debtor
		debtor.Name = displayName(u)
		t := a.Cfg.LanguageFor(u.UserEmail)
		pdf, err := document.RenderInvoice(document.Invoice{
			LogoFile: a.Cfg.LogoFile, Creditor: b.Creditor, IBAN: b.IBAN, Reference: ref,
			Debtor: debtor, Place: b.Place, Date: a.now().In(loc), Period: period, Location: loc,
			Bill: bill, VATPercent: b.Tariff.VATPercent, TariffName: b.TariffName, Text: t,
		})
		if err != nil {
			l.Error("invoice not rendered", "error", err)
			failed = append(failed, u.UserID)
			continue
		}
		month := document.MonthName(t, period)
		msg := mail.Message{
			To:      []string{u.UserEmail},
			Subject: t.F("mail.invoice.subject", month),
			Body: fmt.Sprintf("%s %s\n\n%s\n\n%s\n%s\n", t.S("mail.salutation"), debtor.Name,
				t.F("mail.invoice.body", month, billing.KWh(bill.EnergyKWh, 2), billing.CHFGrouped(bill.Gross)),
				t.S("mail.regards"), b.Signature),
			Attachments: []mail.Attachment{{Name: t.F("invoice.file", period, fileName(u)), Data: pdf}},
		}
		if err := a.Mail.Send(ctx, msg); err != nil {
			l.Error("invoice not sent", "error", err)
			failed = append(failed, u.UserID)
			continue
		}
		if !a.Cfg.DryRun {
			if err := a.Store.MarkInvoiceSent(ctx, u, period, bill.Gross, ref); err != nil {
				return fmt.Errorf("invoice for %s sent but not recorded (it may be sent again): %w", u.UserID, err)
			}
		}
		sent++
		l.Info(a.done("invoice"), "energy_kwh", billing.KWh(bill.EnergyKWh, 3), "chf", billing.CHF(bill.Gross))
	}
	a.log().Info("invoicing finished", "period", period.String(), "done", sent, "dry_run", a.Cfg.DryRun, "failed", len(failed))
	if len(failed) > 0 {
		return fmt.Errorf("%d invoice(s) for %s not sent (users %s)", len(failed), period, strings.Join(failed, ", "))
	}
	return nil
}

// Report sends the annual report for year to REPORT_TO only (it shows the
// usage of every user). It is sent once; the charge history is collected
// first.
func (a *App) Report(ctx context.Context, year int) error {
	if err := a.Cfg.NeedReport(); err != nil {
		return err
	}
	loc := a.Cfg.Location
	from := time.Date(year, 1, 1, 0, 0, 0, 0, loc)
	unlock, err := a.Store.Lock(ctx, "report")
	if err != nil {
		return err
	}
	defer unlock()
	if err := a.collect(ctx, from); err != nil {
		return fmt.Errorf("collect before the report: %w", err)
	}
	done, err := a.Store.ReportSent(ctx, year)
	if err != nil {
		return fmt.Errorf("read report record: %w", err)
	}
	if done && !a.Cfg.DryRun {
		a.log().Info("annual report already sent", "year", year)
		return nil
	}
	sessions, err := a.Store.Sessions(ctx, from, from.AddDate(1, 0, 0))
	if err != nil {
		return fmt.Errorf("read sessions: %w", err)
	}
	recorded, err := a.Store.Invoiced(ctx, billing.Month{Year: year, Month: time.January}, billing.Month{Year: year + 1, Month: time.January})
	if err != nil {
		return fmt.Errorf("read invoice records: %w", err)
	}
	users, err := billing.Yearly(sessions, recorded, a.Cfg.Billing.Tariff, loc)
	if err != nil {
		return fmt.Errorf("price the annual report: %w", err)
	}
	t := a.Cfg.Billing.Language
	pdf, err := document.RenderReport(document.Report{
		LogoFile: a.Cfg.LogoFile, Title: a.Cfg.Report.Title, Year: year, Date: a.now().In(loc), Users: users,
		Text: t,
	})
	if err != nil {
		return fmt.Errorf("render report: %w", err)
	}
	total := new(big.Rat)
	var open int64
	for _, u := range users {
		total.Add(total, u.TotalEnergy)
		for _, m := range u.Months {
			if m.Paid != nil && *m.Paid < m.Cost.Gross {
				open += m.Cost.Gross - *m.Paid
			}
		}
	}
	openText := ""
	if open > 0 {
		openText = " " + t.F("mail.report.open", billing.CHFGrouped(open))
	}
	if n, kwh := billing.Unassigned(sessions); n > 0 {
		a.warnUnassigned(sessions, strconv.Itoa(year))
		openText += "\n\n" + t.F("mail.report.unassigned", n, billing.KWh(kwh, 1))
	}
	salutation := a.Cfg.Report.Salutation
	if salutation == "" {
		salutation = t.S("mail.salutation")
	}
	msg := mail.Message{
		To:      []string{a.Cfg.Report.To},
		Subject: t.F("mail.report.subject", year),
		Body: fmt.Sprintf("%s\n\n%s%s\n\n%s\n%s\n", salutation,
			t.F("mail.report.body", year, len(users), billing.KWh(total, 1)), openText, t.S("mail.regards"), a.Cfg.Billing.Signature),
		Attachments: []mail.Attachment{{Name: t.F("report.file", year), Data: pdf}},
	}
	if err := a.Mail.Send(ctx, msg); err != nil {
		return fmt.Errorf("send annual report: %w", err)
	}
	if !a.Cfg.DryRun {
		if err := a.Store.MarkReportSent(ctx, year); err != nil {
			return fmt.Errorf("annual report sent but not recorded: %w", err)
		}
	}
	a.log().Info(a.done("annual report"), "year", year, "users", len(users))
	return nil
}

// ImportPayments reads one camt.053/054 file and stores its payments. It
// returns the file content and how many payments were new.
func (a *App) ImportPayments(ctx context.Context, r io.Reader) (camt.Result, int, error) {
	res, err := camt.Parse(r)
	if err != nil {
		return camt.Result{}, 0, err
	}
	// Payments booked on another account of the same file are not ours;
	// with an account to check, a file that names none is not trusted.
	if account := a.Cfg.PaymentAccount(); account != "" {
		mine := res.Payments[:0]
		for _, p := range res.Payments {
			if p.Account != account {
				where := "an account the file does not name as IBAN"
				if p.Account != "" {
					where = qrbill.FormatIBAN(p.Account)
				}
				res.Skipped = append(res.Skipped, fmt.Sprintf("payment %s: booked on another account (%s)", p.ID, where))
				continue
			}
			mine = append(mine, p)
		}
		res.Payments = mine
	}
	added, err := a.Store.AddPayments(ctx, res.Payments)
	if err != nil {
		return camt.Result{}, 0, fmt.Errorf("store payments: %w", err)
	}
	a.log().Info("payments imported", "payments", len(res.Payments), "new", added, "skipped", len(res.Skipped))
	return res, added, nil
}

// OpenItems returns the invoices that are not paid exactly and the
// payments that match no invoice.
func (a *App) OpenItems(ctx context.Context) ([]store.InvoiceStatus, []camt.Payment, error) {
	unpaid, err := a.Store.Unpaid(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read unpaid invoices: %w", err)
	}
	unmatched, err := a.Store.Unmatched(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read unmatched payments: %w", err)
	}
	return unpaid, unmatched, nil
}

// warnUnassigned logs sessions without a Zaptec user: charging without
// authentication or with a tag that belongs to no user. They are not billed.
func (a *App) warnUnassigned(sessions []billing.Session, period string) {
	if n, kwh := billing.Unassigned(sessions); n > 0 {
		a.log().Warn("sessions without a Zaptec user are not billed; check the authentication of the charging station",
			"period", period, "sessions", n, "kwh", billing.KWh(kwh, 2))
	}
}

// done names the outcome of a send for the log.
func (a *App) done(what string) string {
	if a.Cfg.DryRun {
		return what + " written (dry run)"
	}
	return what + " sent"
}

func displayName(u billing.Usage) string {
	if u.UserName != "" {
		return u.UserName
	}
	return u.UserEmail
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9]+`)

func fileName(u billing.Usage) string {
	n := strings.Trim(unsafeChars.ReplaceAllString(displayName(u), "_"), "_")
	id := unsafeChars.ReplaceAllString(u.UserID, "")
	if len(id) > 8 {
		id = id[:8]
	}
	if n == "" {
		return id
	}
	return n + "-" + id
}
