// Command zaptecctl collects the charge history of a Zaptec installation,
// bills each user monthly with a Swiss QR-bill and sends an annual report.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"
	_ "time/tzdata" // the image has no zoneinfo

	"github.com/benascode/zaptec-billing-app/go/internal/app"
	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/config"
	"github.com/benascode/zaptec-billing-app/go/internal/mail"
	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
	"github.com/benascode/zaptec-billing-app/go/internal/store"
	"github.com/benascode/zaptec-billing-app/go/internal/zaptec"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

const usage = `zaptecctl - Zaptec charge history, monthly invoices with Swiss QR-bill, annual report

Usage:
  zaptecctl collect                          copy the charge history into the database
  zaptecctl invoice [--period YYYY-MM] [--dry-run]
                                             send the invoices (default: previous month)
  zaptecctl report  [--year YYYY] [--dry-run]
                                             send the annual report (default: previous year)
  zaptecctl run     [--dry-run]              run all three on the built-in schedule
  zaptecctl check                            check settings, database and Zaptec login
  zaptecctl payments import FILE...          store the payments of camt.053/054 bank files
                                             ("-" reads one file from standard input)
  zaptecctl payments open                    list invoices not paid exactly and payments
                                             that match no invoice
  zaptecctl version

All settings come from environment variables (see README). --dry-run
writes PDFs and mail texts to OUTPUT_DIR instead of sending them.
`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		slog.Error("failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stdout, usage)
		return errors.New("missing command")
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stdout)
	fs.Usage = func() { _, _ = fmt.Fprint(stdout, usage) }
	dryRun := fs.Bool("dry-run", false, "write PDFs and mails to OUTPUT_DIR instead of sending")
	period := fs.String("period", "", "month to invoice, YYYY-MM")
	year := fs.Int("year", 0, "year of the annual report")

	switch cmd {
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, version)
		return nil
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return nil
	case "payments":
		return payments(ctx, args, stdin, stdout)
	case "collect", "invoice", "report", "run", "check":
	default:
		_, _ = fmt.Fprint(stdout, usage)
		return fmt.Errorf("unknown command %q", cmd)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if cmd != "invoice" && *period != "" {
		return errors.New("--period only applies to invoice")
	}
	if cmd != "report" && *year != 0 {
		return errors.New("--year only applies to report")
	}
	if (cmd == "collect" || cmd == "check") && *dryRun {
		return fmt.Errorf("--dry-run does not apply to %s", cmd)
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if *dryRun {
		cfg.DryRun = true
	}
	a, closeFn, err := wire(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeFn()
	slog.Info("zaptecctl", "version", version, "command", cmd, "dry_run", cfg.DryRun)

	now := time.Now().In(cfg.Location)
	switch cmd {
	case "collect":
		return a.Collect(ctx)
	case "check":
		return a.Check(ctx)
	case "invoice":
		p := billing.MonthOf(now, cfg.Location).Prev()
		if *period != "" {
			if p, err = billing.ParseMonth(*period); err != nil {
				return err
			}
			if !p.End(cfg.Location).Before(now) && !cfg.DryRun {
				return fmt.Errorf("period %s is not over yet", p)
			}
		}
		return a.Invoice(ctx, p)
	case "report":
		y := now.Year() - 1
		if *year != 0 {
			y = *year
			if y >= now.Year() && !cfg.DryRun {
				return fmt.Errorf("year %d is not over yet", y)
			}
		}
		return a.Report(ctx, y)
	default:
		return a.Run(ctx)
	}
}

// payments runs "payments import" and "payments open"; they only need the
// database.
func payments(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	var sub string
	var files []string
	if len(args) > 0 {
		sub, files = args[0], args[1:]
	}
	if sub != "import" && sub != "open" {
		_, _ = fmt.Fprint(stdout, usage)
		return errors.New("payments: want import or open")
	}
	switch {
	case sub == "import" && len(files) == 0:
		return errors.New("payments import: no file given")
	case sub == "open" && len(files) > 0:
		return fmt.Errorf("unexpected argument %q", files[0])
	case slices.Contains(files, "-") && len(files) > 1:
		return errors.New(`payments import: "-" (standard input) only alone`)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	a, closeFn, err := wire(ctx, cfg)
	if err != nil {
		return err
	}
	defer closeFn()
	if sub == "open" {
		return printOpen(ctx, a, stdout)
	}
	for _, name := range files {
		if err := importFile(ctx, a, name, stdin, stdout); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func importFile(ctx context.Context, a *app.App, name string, stdin io.Reader, stdout io.Writer) error {
	r := stdin
	if name != "-" {
		f, err := os.Open(name) // #nosec G304 G703 -- the operator names the file on the command line
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	res, added, err := a.ImportPayments(ctx, r)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%s: %d payment(s), %d new, %d already imported\n", name, len(res.Payments), added, len(res.Payments)-added)
	for _, why := range res.Skipped {
		_, _ = fmt.Fprintf(stdout, "  skipped: %s\n", why)
	}
	return nil
}

func printOpen(ctx context.Context, a *app.App, stdout io.Writer) error {
	unpaid, unmatched, err := a.OpenItems(ctx)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Invoices not paid exactly: %d\n", len(unpaid))
	for _, x := range unpaid {
		state := "open"
		switch {
		case x.Paid > x.Gross:
			state = "overpaid"
		case x.Paid > 0:
			state = "partly paid"
		}
		_, _ = fmt.Fprintf(stdout, "  %s  %-11s  CHF %10s  paid %10s  %s  %s\n", x.Period, state,
			billing.CHFGrouped(x.Gross), billing.CHFGrouped(x.Paid), qrbill.FormatReference(x.Reference), x.UserEmail)
	}
	_, _ = fmt.Fprintf(stdout, "Payments without an invoice: %d\n", len(unmatched))
	for _, p := range unmatched {
		_, _ = fmt.Fprintf(stdout, "  %s  CHF %10s  %s  %s\n", p.BookedOn.Format(time.DateOnly),
			billing.CHFGrouped(p.Amount), qrbill.FormatReference(p.Reference), p.Debtor)
	}
	return nil
}

func wire(ctx context.Context, cfg *config.Config) (*app.App, func(), error) {
	poolCfg, err := cfg.PoolConfig()
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(ctx, poolCfg)
	if err != nil {
		return nil, nil, err
	}
	var sender mail.Sender = mail.SMTP{
		Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, Username: cfg.SMTP.Username,
		Password: cfg.SMTP.Password, From: cfg.SMTP.From, FromName: cfg.SMTP.FromName,
	}
	if cfg.DryRun {
		sender = mail.Directory{Dir: cfg.OutDir}
	}
	a := &app.App{
		Cfg: cfg,
		Zaptec: &zaptec.Client{
			BaseURL: cfg.Zaptec.BaseURL, Username: cfg.Zaptec.Username, Password: cfg.Zaptec.Password,
			UserAgent: "zaptecctl/" + version + " (+https://github.com/benascode/zaptec-billing-app)",
		},
		Store: st,
		Mail:  sender,
	}
	return a, st.Close, nil
}
