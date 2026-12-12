// Package store keeps charging sessions and the record of sent invoices
// and reports in PostgreSQL.
package store

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/camt"
	"github.com/benascode/zaptec-billing-app/go/internal/zaptec"
)

// Store is a connection pool with the application's queries.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects and creates or updates the schema.
func Open(ctx context.Context, cfg *pgxpool.Config) (*Store, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	s := &Store{pool: pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// schema is idempotent; an advisory lock serialises concurrent starts.
var schema = []string{
	`SELECT pg_advisory_xact_lock(4711001)`,
	`CREATE TABLE IF NOT EXISTS charge_sessions (
		id          text PRIMARY KEY,
		user_id     text NOT NULL DEFAULT '',
		user_email  text NOT NULL DEFAULT '',
		user_name   text NOT NULL DEFAULT '',
		charger_id  text NOT NULL DEFAULT '',
		device_id   text NOT NULL DEFAULT '',
		token_name  text NOT NULL DEFAULT '',
		started_at  timestamptz,
		ended_at    timestamptz NOT NULL,
		energy_kwh  numeric NOT NULL,
		updated_at  timestamptz NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS charge_sessions_ended_at ON charge_sessions (ended_at)`,
	`CREATE TABLE IF NOT EXISTS invoices (
		user_id        text NOT NULL,
		period         date NOT NULL,
		user_email     text NOT NULL,
		energy_kwh     numeric NOT NULL,
		amount_rappen  bigint NOT NULL,
		sent_at        timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (user_id, period)
	)`,
	// Installation of the session (empty for sessions stored before; the
	// next collect fetches their installation's history again).
	`ALTER TABLE charge_sessions ADD COLUMN IF NOT EXISTS installation_id text NOT NULL DEFAULT ''`,
	`ALTER TABLE charge_sessions ADD COLUMN IF NOT EXISTS installation_name text NOT NULL DEFAULT ''`,
	// Payment reference of the invoice (empty for invoices sent before).
	`ALTER TABLE invoices ADD COLUMN IF NOT EXISTS reference text NOT NULL DEFAULT ''`,
	// Customer numbers for the payment references; never reused.
	`CREATE TABLE IF NOT EXISTS customers (
		user_id     text PRIMARY KEY,
		number      bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
		created_at  timestamptz NOT NULL DEFAULT now()
	)`,
	// Incoming payments from bank files (camt.053/054).
	`CREATE TABLE IF NOT EXISTS payments (
		id             text PRIMARY KEY,
		reference      text NOT NULL,
		amount_rappen  bigint NOT NULL,
		booked_on      date NOT NULL,
		debtor         text NOT NULL DEFAULT '',
		imported_at    timestamptz NOT NULL DEFAULT now()
	)`,
	`CREATE INDEX IF NOT EXISTS payments_reference ON payments (reference)`,
	`CREATE TABLE IF NOT EXISTS reports (
		year     integer PRIMARY KEY,
		sent_at  timestamptz NOT NULL DEFAULT now()
	)`,
}

func (s *Store) migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, stmt := range schema {
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("database schema: %w", err)
			}
		}
		return nil
	})
}

// LatestEnd returns the end of the most recent stored session of an
// installation, or the zero time if there is none.
func (s *Store) LatestEnd(ctx context.Context, installationID string) (time.Time, error) {
	var t *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT max(ended_at) FROM charge_sessions WHERE installation_id = $1`,
		installationID).Scan(&t); err != nil {
		return time.Time{}, err
	}
	if t == nil {
		return time.Time{}, nil
	}
	return *t, nil
}

// Upsert stores sessions (new ones are inserted, changed ones updated) and
// removes sessions Zaptec has voided or replaced. It returns how many rows
// were written or removed.
func (s *Store) Upsert(ctx context.Context, sessions []zaptec.Session) (int, error) {
	batch := &pgx.Batch{}
	for _, x := range sessions {
		if x.Invalid {
			batch.Queue(`DELETE FROM charge_sessions WHERE id = $1`, x.ID)
			continue
		}
		if x.EndedAt.IsZero() {
			continue
		}
		var started *time.Time
		if !x.StartedAt.IsZero() {
			started = &x.StartedAt
		}
		energy := x.EnergyText
		if energy == "" {
			energy = billing.Decimal(x.EnergyKWh)
		}
		batch.Queue(`INSERT INTO charge_sessions
			(id, user_id, user_email, user_name, charger_id, device_id, token_name, installation_id, installation_name,
			 started_at, ended_at, energy_kwh)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::numeric)
			ON CONFLICT (id) DO UPDATE SET
				user_id = EXCLUDED.user_id, user_email = EXCLUDED.user_email, user_name = EXCLUDED.user_name,
				charger_id = EXCLUDED.charger_id, device_id = EXCLUDED.device_id, token_name = EXCLUDED.token_name,
				installation_id = EXCLUDED.installation_id, installation_name = EXCLUDED.installation_name,
				started_at = EXCLUDED.started_at, ended_at = EXCLUDED.ended_at, energy_kwh = EXCLUDED.energy_kwh,
				updated_at = now()
			WHERE (charge_sessions.user_id, charge_sessions.user_email, charge_sessions.user_name,
			       charge_sessions.charger_id, charge_sessions.device_id, charge_sessions.token_name,
			       charge_sessions.installation_id, charge_sessions.installation_name,
			       charge_sessions.started_at, charge_sessions.ended_at, charge_sessions.energy_kwh)
			   IS DISTINCT FROM (EXCLUDED.user_id, EXCLUDED.user_email, EXCLUDED.user_name,
			       EXCLUDED.charger_id, EXCLUDED.device_id, EXCLUDED.token_name,
			       EXCLUDED.installation_id, EXCLUDED.installation_name,
			       EXCLUDED.started_at, EXCLUDED.ended_at, EXCLUDED.energy_kwh)`,
			x.ID, x.UserID, x.UserEmail, x.UserName, x.ChargerID, x.DeviceID, x.TokenName,
			x.InstallationID, x.InstallationName, started, x.EndedAt, energy)
	}
	if batch.Len() == 0 {
		return 0, nil
	}
	written := 0
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		results := tx.SendBatch(ctx, batch)
		for range batch.Len() {
			tag, err := results.Exec()
			if err != nil {
				_ = results.Close()
				return err
			}
			written += int(tag.RowsAffected())
		}
		return results.Close()
	})
	if err != nil {
		return 0, fmt.Errorf("store sessions: %w", err)
	}
	return written, nil
}

// Sessions returns the sessions that ended in [from, to).
func (s *Store) Sessions(ctx context.Context, from, to time.Time) ([]billing.Session, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, user_id, user_name, user_email, installation_id, installation_name,
			ended_at, energy_kwh::text
		FROM charge_sessions WHERE ended_at >= $1 AND ended_at < $2 ORDER BY ended_at, id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []billing.Session
	for rows.Next() {
		var x billing.Session
		var energy string
		if err := rows.Scan(&x.ID, &x.UserID, &x.UserName, &x.UserEmail, &x.InstallationID, &x.InstallationName,
			&x.EndedAt, &energy); err != nil {
			return nil, err
		}
		e, ok := new(big.Rat).SetString(energy)
		if !ok {
			return nil, fmt.Errorf("session %s: invalid energy %q", x.ID, energy)
		}
		x.EnergyKWh = e
		out = append(out, x)
	}
	return out, rows.Err()
}

// InvoiceSent reports whether the user's invoice for period was sent.
func (s *Store) InvoiceSent(ctx context.Context, userID string, period billing.Month) (bool, error) {
	var one int
	err := s.pool.QueryRow(ctx, `SELECT 1 FROM invoices WHERE user_id = $1 AND period = $2`,
		userID, period.Start(time.UTC)).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// MarkInvoiceSent records a sent invoice.
func (s *Store) MarkInvoiceSent(ctx context.Context, u billing.Usage, period billing.Month, gross int64, reference string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO invoices (user_id, period, user_email, energy_kwh, amount_rappen, reference)
		VALUES ($1, $2, $3, $4::numeric, $5, $6) ON CONFLICT (user_id, period) DO NOTHING`,
		u.UserID, period.Start(time.UTC), u.UserEmail, billing.Decimal(u.EnergyKWh), gross, reference)
	return err
}

// CustomerNumber returns the user's customer number, assigning the next
// one on first use.
func (s *Store) CustomerNumber(ctx context.Context, userID string) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT number FROM customers WHERE user_id = $1`, userID).Scan(&n)
	if !errors.Is(err, pgx.ErrNoRows) {
		return n, err
	}
	// ON CONFLICT covers a parallel first use; then read the winner's number.
	err = s.pool.QueryRow(ctx, `INSERT INTO customers (user_id) VALUES ($1)
		ON CONFLICT (user_id) DO NOTHING RETURNING number`, userID).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.pool.QueryRow(ctx, `SELECT number FROM customers WHERE user_id = $1`, userID).Scan(&n)
	}
	return n, err
}

// ReportSent reports whether the annual report for year was sent.
func (s *Store) ReportSent(ctx context.Context, year int) (bool, error) {
	var one int
	err := s.pool.QueryRow(ctx, `SELECT 1 FROM reports WHERE year = $1`, year).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// MarkReportSent records the sent annual report.
func (s *Store) MarkReportSent(ctx context.Context, year int) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO reports (year) VALUES ($1) ON CONFLICT (year) DO NOTHING`, year)
	return err
}

// Invoiced returns the invoices recorded for periods in [from, to).
func (s *Store) Invoiced(ctx context.Context, from, to billing.Month) ([]billing.Recorded, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.user_id, i.period, i.energy_kwh::text, i.amount_rappen, i.reference,
			COALESCE((SELECT sum(p.amount_rappen) FROM payments p WHERE i.reference <> '' AND p.reference = i.reference), 0)
		FROM invoices i WHERE i.period >= $1 AND i.period < $2`, from.Start(time.UTC), to.Start(time.UTC))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []billing.Recorded
	for rows.Next() {
		var r billing.Recorded
		var period time.Time
		var energy string
		if err := rows.Scan(&r.UserID, &period, &energy, &r.Gross, &r.Reference, &r.Paid); err != nil {
			return nil, err
		}
		e, ok := new(big.Rat).SetString(energy)
		if !ok {
			return nil, fmt.Errorf("invoice %s %s: invalid energy %q", r.UserID, period.Format("2006-01"), energy)
		}
		r.Period, r.EnergyKWh = billing.Month{Year: period.Year(), Month: period.Month()}, e
		out = append(out, r)
	}
	return out, rows.Err()
}

// ErrBusy means another run holds the lock.
var ErrBusy = errors.New("another run is in progress")

// LockWait is Lock, but waits for the lock instead of failing.
func (s *Store) LockWait(ctx context.Context, name string) (func(), error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(4711002, hashtext($1))`, name); err != nil {
		conn.Release()
		return nil, fmt.Errorf("%s lock: %w", name, err)
	}
	return func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(4711002, hashtext($1))`, name)
		conn.Release()
	}, nil
}

// Lock takes a database-wide advisory lock for name (e.g. "invoice") so
// two runs cannot send at the same time. Call the returned function to
// release it.
func (s *Store) Lock(ctx context.Context, name string) (func(), error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(4711002, hashtext($1))`, name).Scan(&ok); err != nil {
		conn.Release()
		return nil, err
	}
	if !ok {
		conn.Release()
		return nil, fmt.Errorf("%s: %w", name, ErrBusy)
	}
	return func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(4711002, hashtext($1))`, name)
		conn.Release()
	}, nil
}

// AddPayments stores payments; ones already stored (same ID) are skipped.
// It returns how many were new.
func (s *Store) AddPayments(ctx context.Context, payments []camt.Payment) (int, error) {
	added := 0
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, p := range payments {
			tag, err := tx.Exec(ctx, `INSERT INTO payments (id, reference, amount_rappen, booked_on, debtor)
				VALUES ($1, $2, $3, $4, $5) ON CONFLICT (id) DO NOTHING`,
				p.ID, p.Reference, p.Amount, p.BookedOn, p.Debtor)
			if err != nil {
				return err
			}
			added += int(tag.RowsAffected())
		}
		return nil
	})
	return added, err
}

// InvoiceStatus is a sent invoice with a reference and what was paid.
type InvoiceStatus struct {
	UserID, UserEmail, Reference string
	Period                       billing.Month
	Gross, Paid                  int64
}

// Unpaid returns the invoices with a reference that are not paid exactly
// (open, partly paid or overpaid), oldest first.
func (s *Store) Unpaid(ctx context.Context) ([]InvoiceStatus, error) {
	rows, err := s.pool.Query(ctx, `SELECT i.user_id, i.user_email, i.reference, i.period, i.amount_rappen,
			COALESCE(sum(p.amount_rappen), 0) AS paid
		FROM invoices i LEFT JOIN payments p ON p.reference = i.reference
		WHERE i.reference <> ''
		GROUP BY i.user_id, i.user_email, i.reference, i.period, i.amount_rappen
		HAVING COALESCE(sum(p.amount_rappen), 0) <> i.amount_rappen
		ORDER BY i.period, i.user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InvoiceStatus
	for rows.Next() {
		var x InvoiceStatus
		var period time.Time
		if err := rows.Scan(&x.UserID, &x.UserEmail, &x.Reference, &period, &x.Gross, &x.Paid); err != nil {
			return nil, err
		}
		x.Period = billing.Month{Year: period.Year(), Month: period.Month()}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Unmatched returns the payments whose reference belongs to no invoice.
func (s *Store) Unmatched(ctx context.Context) ([]camt.Payment, error) {
	rows, err := s.pool.Query(ctx, `SELECT p.id, p.reference, p.amount_rappen, p.booked_on, p.debtor
		FROM payments p WHERE NOT EXISTS (SELECT 1 FROM invoices i WHERE i.reference = p.reference)
		ORDER BY p.booked_on, p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []camt.Payment
	for rows.Next() {
		p := camt.Payment{Currency: "CHF"}
		if err := rows.Scan(&p.ID, &p.Reference, &p.Amount, &p.BookedOn, &p.Debtor); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
