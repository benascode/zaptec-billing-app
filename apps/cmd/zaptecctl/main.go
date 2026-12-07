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
	"syscall"
	"time"
	_ "time/tzdata" // the image has no zoneinfo

	"github.com/benascode/zaptec-billing-app/apps/internal/app"
	"github.com/benascode/zaptec-billing-app/apps/internal/billing"
	"github.com/benascode/zaptec-billing-app/apps/internal/config"
	"github.com/benascode/zaptec-billing-app/apps/internal/mail"
	"github.com/benascode/zaptec-billing-app/apps/internal/store"
	"github.com/benascode/zaptec-billing-app/apps/internal/zaptec"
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
  zaptecctl version

All settings come from environment variables (see README). --dry-run
writes PDFs and mail texts to OUTPUT_DIR instead of sending them.
`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		slog.Error("failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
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
