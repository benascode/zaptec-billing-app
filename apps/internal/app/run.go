package app

import (
	"context"
	"time"

	"github.com/benascode/zaptec-billing-app/apps/internal/billing"
	"github.com/benascode/zaptec-billing-app/apps/internal/config"
)

// tick is how often Run compares the clock with the next due time. Wall
// clock comparison (rather than long timers) keeps the schedule right
// after the host was suspended.
const tick = 30 * time.Second

// A failed invoice or report run is retried every retryEvery, at most
// maxRetries times (a day), before the regular schedule takes over again.
const (
	retryEvery = time.Hour
	maxRetries = 24
)

// Run is the long-running mode for Docker Compose: it collects every
// COLLECT_INTERVAL, sends the invoices for the previous month on
// INVOICE_DAY at INVOICE_TIME and the annual report for the previous year
// on 1 January at REPORT_TIME. A failed invoice or report run is retried
// hourly for a day; it only sends what is still missing. Runs missed while
// the process was down are not caught up; use the invoice and report
// commands for that.
func (a *App) Run(ctx context.Context) error {
	loc := a.Cfg.Location
	s := a.Cfg.Schedule
	now := a.now()
	nextCollect := now
	nextInvoice := NextMonthly(now, loc, s.InvoiceDay, s.InvoiceAt)
	nextReport := NextYearly(now, loc, s.ReportAt)
	a.log().Info("scheduler started", "collect_every", s.CollectEvery.String(),
		"next_invoice", nextInvoice.Format(time.RFC3339), "next_report", nextReport.Format(time.RFC3339),
		"dry_run", a.Cfg.DryRun)

	invoiceRetries, reportRetries := 0, 0
	var invoicePeriod billing.Month
	reportYear := 0
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		now = a.now()
		if !now.Before(nextReport) {
			if reportRetries == 0 {
				reportYear = now.In(loc).Year() - 1
			}
			nextReport = NextYearly(now, loc, s.ReportAt)
			if err := a.Report(ctx, reportYear); err != nil {
				a.log().Error("annual report failed", "year", reportYear, "error", err, "retry", reportRetries < maxRetries)
				if reportRetries < maxRetries {
					reportRetries++
					nextReport = now.Add(retryEvery)
				} else {
					reportRetries = 0
				}
			} else {
				reportRetries = 0
			}
		}
		if !now.Before(nextInvoice) {
			if invoiceRetries == 0 {
				invoicePeriod = billing.MonthOf(now, loc).Prev()
			}
			nextInvoice = NextMonthly(now, loc, s.InvoiceDay, s.InvoiceAt)
			if err := a.Invoice(ctx, invoicePeriod); err != nil {
				a.log().Error("invoicing failed", "period", invoicePeriod.String(), "error", err, "retry", invoiceRetries < maxRetries)
				if invoiceRetries < maxRetries {
					invoiceRetries++
					nextInvoice = now.Add(retryEvery)
				} else {
					invoiceRetries = 0
				}
			} else {
				invoiceRetries = 0
			}
		}
		if !now.Before(nextCollect) {
			if err := a.Collect(ctx); err != nil {
				a.log().Error("collect failed", "error", err)
			}
			nextCollect = a.now().Add(s.CollectEvery)
		}
		select {
		case <-ctx.Done():
			a.log().Info("scheduler stopped")
			return nil
		case <-t.C:
		}
	}
}

// NextMonthly returns the first time after now that is day at c in loc.
func NextMonthly(now time.Time, loc *time.Location, day int, c config.Clock) time.Time {
	n := now.In(loc)
	t := time.Date(n.Year(), n.Month(), day, c.Hour, c.Minute, 0, 0, loc)
	if !t.After(now) {
		t = time.Date(n.Year(), n.Month()+1, day, c.Hour, c.Minute, 0, 0, loc)
	}
	return t
}

// NextYearly returns the first time after now that is 1 January at c in loc.
func NextYearly(now time.Time, loc *time.Location, c config.Clock) time.Time {
	n := now.In(loc)
	t := time.Date(n.Year(), time.January, 1, c.Hour, c.Minute, 0, 0, loc)
	if !t.After(now) {
		t = time.Date(n.Year()+1, time.January, 1, c.Hour, c.Minute, 0, 0, loc)
	}
	return t
}
