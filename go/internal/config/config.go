// Package config reads the settings from environment variables. Nothing
// installation-specific has a default: names, addresses, IBAN, reference
// and credentials always come from the environment (a local .env file for
// Docker Compose, a Kubernetes Secret on OpenShift).
//
// Payment references are generated per invoice (see billing.Reference).
package config

import (
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/mail"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/benascode/zaptec-billing-app/go/internal/billing"
	"github.com/benascode/zaptec-billing-app/go/internal/i18n"
	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
)

// Config holds all settings. Which ones are required depends on the
// command; see the Need* methods.
type Config struct {
	Location *time.Location
	DryRun   bool
	OutDir   string
	LogoFile string

	Zaptec struct {
		BaseURL         string
		Username        string
		Password        string
		InstallationIDs []string
		HistoryMonths   int
	}

	Database struct {
		URL      string
		Host     string
		Port     string
		Name     string
		User     string
		Password string
		SSLMode  string
	}

	SMTP struct {
		Host     string
		Port     int
		Username string
		Password string
		From     string
		FromName string
	}

	Billing struct {
		Tariff          billing.Tariff
		TariffName      string
		Creditor        qrbill.Address
		IBAN            string
		ReferencePrefix string         // digits put in front of every payment reference
		AccountIBAN     string         // account the bank books payments on, if not IBAN
		Debtor          qrbill.Address // street, building, post code, town of the property; name per user
		Place           string
		Signature       string
		Language        i18n.T            // invoices, report and their mails
		UserLanguages   map[string]i18n.T // by lower-case e-mail address
	}

	Report struct {
		To         string
		Salutation string
		Title      string
	}

	Schedule struct {
		CollectEvery time.Duration
		InvoiceDay   int
		InvoiceAt    Clock
		ReportAt     Clock
	}
}

// Clock is a time of day.
type Clock struct{ Hour, Minute int }

// Getenv looks up one variable; os.LookupEnv in production.
type Getenv func(string) (string, bool)

// Load reads the configuration from the process environment.
func Load() (*Config, error) { return LoadFrom(os.LookupEnv) }

// LoadFrom reads the configuration with get. It checks formats only;
// required values are checked per command by the Need* methods.
func LoadFrom(get Getenv) (*Config, error) {
	r := reader{get: get}
	c := &Config{}

	tz := r.str("TZ", "Europe/Zurich")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("TZ: %w", err)
	}
	c.Location = loc
	c.DryRun = r.boolean("DRY_RUN", false)
	c.OutDir = r.str("OUTPUT_DIR", "output")
	c.LogoFile = r.str("LOGO_FILE", "")

	c.Zaptec.BaseURL = r.str("ZAPTEC_API_URL", "https://api.zaptec.com")
	c.Zaptec.Username = r.str("ZAPTEC_USERNAME", "")
	c.Zaptec.Password = r.str("ZAPTEC_PASSWORD", "")
	c.Zaptec.InstallationIDs = r.list("ZAPTEC_INSTALLATION_ID", "ZAPTEC_INSTALLATION_IDS")
	c.Zaptec.HistoryMonths = r.integer("ZAPTEC_HISTORY_MONTHS", 13)

	c.Database.URL = r.str("DATABASE_URL", "")
	c.Database.Host = r.str("POSTGRES_HOST", "localhost")
	c.Database.Port = r.str("POSTGRES_PORT", "5432")
	c.Database.Name = r.str("POSTGRES_DB", "")
	c.Database.User = r.str("POSTGRES_USER", "")
	c.Database.Password = r.str("POSTGRES_PASSWORD", "")
	c.Database.SSLMode = r.str("POSTGRES_SSLMODE", "prefer")

	c.SMTP.Host = r.str("SMTP_HOST", "")
	c.SMTP.Port = r.integer("SMTP_PORT", 587)
	c.SMTP.Username = r.str("SMTP_USERNAME", "")
	c.SMTP.Password = r.str("SMTP_PASSWORD", "")
	c.SMTP.From = r.str("MAIL_FROM", "")
	c.SMTP.FromName = r.str("MAIL_FROM_NAME", "")

	c.Billing.Tariff.Prices = r.prices("TARIFF_CHF_PER_KWH", "TARIFF_SCHEDULE", loc)
	c.Billing.Tariff.VATPercent = r.decimal("VAT_PERCENT")
	c.Billing.TariffName = r.str("TARIFF_NAME", "")
	c.Billing.Creditor = qrbill.Address{
		Name:           r.str("CREDITOR_NAME", ""),
		Street:         r.str("CREDITOR_STREET", ""),
		BuildingNumber: r.str("CREDITOR_BUILDING_NUMBER", ""),
		PostCode:       r.str("CREDITOR_POSTCODE", ""),
		Town:           r.str("CREDITOR_TOWN", ""),
		Country:        r.str("CREDITOR_COUNTRY", "CH"),
	}
	c.Billing.IBAN = r.str("CREDITOR_IBAN", "")
	c.Billing.ReferencePrefix = r.str("PAYMENT_REFERENCE_PREFIX", "")
	if v := r.str("PAYMENT_ACCOUNT_IBAN", ""); v != "" {
		v = strings.ToUpper(strings.ReplaceAll(v, " ", ""))
		if qrbill.ValidateIBAN(v) != nil { // the error would show the account
			r.fail("PAYMENT_ACCOUNT_IBAN", errors.New("want a valid CH or LI IBAN"))
		}
		c.Billing.AccountIBAN = v
	}
	if r.str("PAYMENT_REFERENCE", "") != "" {
		r.fail("PAYMENT_REFERENCE", errors.New("no longer used: every invoice gets its own reference (optional PAYMENT_REFERENCE_PREFIX)"))
	}
	c.Billing.Debtor = qrbill.Address{
		Street:         r.str("DEBTOR_STREET", ""),
		BuildingNumber: r.str("DEBTOR_BUILDING_NUMBER", ""),
		PostCode:       r.str("DEBTOR_POSTCODE", ""),
		Town:           r.str("DEBTOR_TOWN", ""),
		Country:        r.str("DEBTOR_COUNTRY", "CH"),
	}
	c.Billing.Place = r.str("INVOICE_PLACE", "")
	c.Billing.Signature = r.str("MAIL_SIGNATURE", "")
	c.Billing.Language = r.language("INVOICE_LANGUAGE")
	c.Billing.UserLanguages = r.userLanguages("USER_LANGUAGES")

	c.Report.To = r.str("REPORT_TO", "")
	c.Report.Salutation = r.str("REPORT_SALUTATION", "") // empty: the language's greeting
	c.Report.Title = r.str("REPORT_TITLE", "")

	c.Schedule.CollectEvery = r.duration("COLLECT_INTERVAL", time.Hour)
	c.Schedule.InvoiceDay = r.integer("INVOICE_DAY", 1)
	c.Schedule.InvoiceAt = r.clock("INVOICE_TIME", Clock{6, 0})
	c.Schedule.ReportAt = r.clock("REPORT_TIME", Clock{7, 0})

	if r.err != nil {
		return nil, r.err
	}
	if c.Schedule.InvoiceDay < 1 || c.Schedule.InvoiceDay > 28 {
		return nil, errors.New("INVOICE_DAY: must be between 1 and 28")
	}
	if c.Schedule.CollectEvery < time.Minute {
		return nil, errors.New("COLLECT_INTERVAL: must be at least 1m")
	}
	if u, err := url.Parse(c.Zaptec.BaseURL); err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("ZAPTEC_API_URL: must be an https:// URL")
	}
	if c.Zaptec.HistoryMonths < 1 {
		return nil, errors.New("ZAPTEC_HISTORY_MONTHS: must be at least 1")
	}
	return c, nil
}

// NeedZaptec checks the settings of the collect step.
func (c *Config) NeedZaptec() error {
	if err := required(map[string]string{
		"ZAPTEC_USERNAME": c.Zaptec.Username,
		"ZAPTEC_PASSWORD": c.Zaptec.Password,
	}); err != nil {
		return err
	}
	if len(c.Zaptec.InstallationIDs) == 0 {
		return errors.New("missing settings: ZAPTEC_INSTALLATION_ID or ZAPTEC_INSTALLATION_IDS")
	}
	return nil
}

// NeedMail checks the SMTP settings (not needed in dry-run mode).
func (c *Config) NeedMail() error {
	if c.DryRun {
		return nil
	}
	if err := required(map[string]string{
		"SMTP_HOST":     c.SMTP.Host,
		"SMTP_USERNAME": c.SMTP.Username,
		"SMTP_PASSWORD": c.SMTP.Password,
		"MAIL_FROM":     c.SMTP.From,
	}); err != nil {
		return err
	}
	if _, err := mail.ParseAddress(c.SMTP.From); err != nil {
		return fmt.Errorf("MAIL_FROM: %w", err)
	}
	if c.SMTP.Port < 1 || c.SMTP.Port > 65535 {
		return errors.New("SMTP_PORT: not a port number")
	}
	return nil
}

// NeedTariff checks the price settings.
func (c *Config) NeedTariff() error {
	var missing []string
	if len(c.Billing.Tariff.Prices) == 0 {
		missing = append(missing, "TARIFF_CHF_PER_KWH or TARIFF_SCHEDULE")
	}
	if c.Billing.Tariff.VATPercent == nil {
		missing = append(missing, "VAT_PERCENT")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing settings: %s", strings.Join(missing, ", "))
	}
	if c.Billing.Tariff.VATPercent.Sign() < 0 || c.Billing.Tariff.VATPercent.Cmp(big.NewRat(100, 1)) >= 0 {
		return errors.New("VAT_PERCENT: must be between 0 and 100")
	}
	return nil
}

// NeedInvoice checks everything the invoice step needs.
func (c *Config) NeedInvoice() error {
	if err := c.NeedTariff(); err != nil {
		return err
	}
	if err := required(map[string]string{
		"TARIFF_NAME":   c.Billing.TariffName,
		"INVOICE_PLACE": c.Billing.Place,
	}); err != nil {
		return err
	}
	if err := c.NeedMail(); err != nil {
		return err
	}
	// Validate creditor, IBAN, reference prefix and the property address
	// with a placeholder debtor and the longest customer number expected.
	maxCustomer := int64(999999) // creditor reference: 21 characters
	if qrbill.IsQRIBAN(c.Billing.IBAN) {
		maxCustomer = 99999999 // QR reference: 26 digits
	}
	ref, err := billing.Reference(c.Billing.IBAN, c.Billing.ReferencePrefix, maxCustomer, billing.Month{Year: 2099, Month: time.December})
	if err != nil {
		return fmt.Errorf("PAYMENT_REFERENCE_PREFIX: %w", err)
	}
	debtor := c.Billing.Debtor
	debtor.Name = "x"
	b := qrbill.Bill{IBAN: c.Billing.IBAN, Creditor: c.Billing.Creditor, Currency: "CHF",
		Debtor: &debtor, Reference: ref}
	if err := b.Validate(); err != nil {
		return fmt.Errorf("invoice settings (CREDITOR_*, DEBTOR_*): %w", err)
	}
	return nil
}

// NeedReport checks everything the report step needs.
func (c *Config) NeedReport() error {
	if err := c.NeedTariff(); err != nil {
		return err
	}
	if err := required(map[string]string{"REPORT_TO": c.Report.To}); err != nil {
		return err
	}
	if _, err := mail.ParseAddress(c.Report.To); err != nil {
		return fmt.Errorf("REPORT_TO: %w", err)
	}
	return c.NeedMail()
}

// PoolConfig returns the database settings: DATABASE_URL if set,
// otherwise the POSTGRES_* variables (the same ones the postgres image
// uses).
func (c *Config) PoolConfig() (*pgxpool.Config, error) {
	if c.Database.URL != "" {
		cfg, err := pgxpool.ParseConfig(c.Database.URL)
		if err != nil {
			return nil, errors.New("DATABASE_URL: invalid connection string")
		}
		return cfg, nil
	}
	if err := required(map[string]string{
		"POSTGRES_DB":       c.Database.Name,
		"POSTGRES_USER":     c.Database.User,
		"POSTGRES_PASSWORD": c.Database.Password,
	}); err != nil {
		return nil, err
	}
	if _, err := strconv.ParseUint(c.Database.Port, 10, 16); err != nil {
		return nil, errors.New("POSTGRES_PORT: not a port number")
	}
	// Build one URL so pgx derives TLS settings from the real host.
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.Database.User, c.Database.Password),
		Host:     net.JoinHostPort(c.Database.Host, c.Database.Port),
		Path:     "/" + c.Database.Name,
		RawQuery: url.Values{"sslmode": {c.Database.SSLMode}}.Encode(),
	}
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, errors.New("POSTGRES_*: invalid database settings")
	}
	return cfg, nil
}

func required(values map[string]string) error {
	var missing []string
	for k, v := range values {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return fmt.Errorf("missing settings: %s", strings.Join(missing, ", "))
}

type reader struct {
	get Getenv
	err error
}

func (r *reader) fail(key string, err error) {
	if r.err == nil {
		r.err = fmt.Errorf("%s: %w", key, err)
	}
}

func (r *reader) str(key, def string) string {
	if v, ok := r.get(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func (r *reader) integer(key string, def int) int {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		r.fail(key, errors.New("not a whole number"))
	}
	return n
}

func (r *reader) boolean(key string, def bool) bool {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail(key, errors.New("want true or false"))
	}
	return b
}

func (r *reader) duration(key string, def time.Duration) time.Duration {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		r.fail(key, errors.New("want a duration such as 1h or 30m"))
	}
	return d
}

func (r *reader) decimal(key string) *big.Rat {
	v := r.str(key, "")
	if v == "" {
		return nil
	}
	d, err := billing.ParseDecimal(v)
	if err != nil {
		r.fail(key, err)
	}
	return d
}

// list reads one value (oneKey) or a list separated by commas or spaces
// (listKey); duplicates are an error.
func (r *reader) list(oneKey, listKey string) []string {
	one, many := r.str(oneKey, ""), r.str(listKey, "")
	if one != "" && many != "" {
		r.fail(listKey, fmt.Errorf("set either %s or %s, not both", oneKey, listKey))
		return nil
	}
	if one != "" {
		return []string{one}
	}
	out := splitList(many)
	for i, v := range out {
		if slices.Contains(out[:i], v) {
			r.fail(listKey, fmt.Errorf("entry %d appears twice", i+1)) // values may be secret
			return nil
		}
	}
	return out
}

func (r *reader) language(key string) i18n.T {
	t, err := i18n.For(r.str(key, i18n.Default))
	if err != nil {
		r.fail(key, err)
	}
	return t
}

// userLanguages reads "address=language" entries separated by commas or
// spaces.
func (r *reader) userLanguages(key string) map[string]i18n.T {
	out := map[string]i18n.T{}
	// Errors name the entry by number: addresses must not reach CI logs.
	for i, e := range splitList(r.str(key, "")) {
		addr, lang, ok := strings.Cut(e, "=")
		if !ok || !strings.Contains(addr, "@") {
			r.fail(key, fmt.Errorf("entry %d: want address=language", i+1))
			return nil
		}
		t, err := i18n.For(strings.ToLower(lang))
		if err != nil {
			r.fail(key, fmt.Errorf("entry %d: want a language of %v", i+1, i18n.Languages))
			return nil
		}
		out[strings.ToLower(addr)] = t
	}
	return out
}

// LanguageFor returns the language of a user's invoice.
func (c *Config) LanguageFor(email string) i18n.T {
	if t, ok := c.Billing.UserLanguages[strings.ToLower(strings.TrimSpace(email))]; ok {
		return t
	}
	return c.Billing.Language
}

// prices reads either one flat price (flatKey) or a schedule (scheduleKey)
// of "YYYY-MM-DD=price" entries, separated by commas or spaces; a price
// applies from 00:00 (loc) of its day until the next one.
func (r *reader) prices(flatKey, scheduleKey string, loc *time.Location) []billing.Price {
	flat, schedule := r.str(flatKey, ""), r.str(scheduleKey, "")
	switch {
	case flat != "" && schedule != "":
		r.fail(scheduleKey, fmt.Errorf("set either %s or %s, not both", flatKey, scheduleKey))
		return nil
	case flat != "":
		p := r.decimal(flatKey)
		if p != nil && p.Sign() <= 0 {
			r.fail(flatKey, errors.New("must be positive"))
		}
		if p == nil {
			return nil
		}
		return []billing.Price{{PerKWh: p}}
	case schedule == "":
		return nil
	}
	var out []billing.Price
	perMonth := map[string]int{}
	for _, e := range splitList(schedule) {
		day, price, ok := strings.Cut(e, "=")
		from, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(day), loc)
		if !ok || err != nil {
			r.fail(scheduleKey, fmt.Errorf("%q: want YYYY-MM-DD=price", e))
			return nil
		}
		p, err := billing.ParseDecimal(strings.TrimSpace(price))
		if err != nil || p.Sign() <= 0 {
			r.fail(scheduleKey, fmt.Errorf("%q: the price must be a positive number", e))
			return nil
		}
		out = append(out, billing.Price{From: from, PerKWh: p})
	}
	slices.SortFunc(out, func(a, b billing.Price) int { return a.From.Compare(b.From) })
	for i, p := range out {
		if i > 0 && p.From.Equal(out[i-1].From) {
			r.fail(scheduleKey, fmt.Errorf("%s appears twice", p.From.Format("2006-01-02")))
			return nil
		}
		m := p.From.Format("2006-01")
		if perMonth[m] == 0 && p.From.Day() > 1 && i > 0 {
			perMonth[m]++ // the previous price still applies at the start of the month
		}
		if perMonth[m]++; perMonth[m] > billing.MaxLines {
			r.fail(scheduleKey, fmt.Errorf("more than %d prices in %s do not fit on one invoice", billing.MaxLines, m))
			return nil
		}
	}
	return out
}

// splitList splits a setting at commas, spaces and tabs.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(c rune) bool { return c == ',' || c == ' ' || c == '\t' })
}

func (r *reader) clock(key string, def Clock) Clock {
	v := r.str(key, "")
	if v == "" {
		return def
	}
	t, err := time.Parse("15:04", v)
	if err != nil {
		r.fail(key, errors.New("want HH:MM"))
		return def
	}
	return Clock{t.Hour(), t.Minute()}
}

// PaymentAccount returns the IBAN incoming payments must be booked on:
// PAYMENT_ACCOUNT_IBAN, else CREDITOR_IBAN unless it is a QR-IBAN (the
// bank books QR-IBAN payments on another IBAN). Empty means not checked.
func (c *Config) PaymentAccount() string {
	if c.Billing.AccountIBAN != "" {
		return c.Billing.AccountIBAN
	}
	iban := strings.ToUpper(strings.ReplaceAll(c.Billing.IBAN, " ", ""))
	if iban == "" || qrbill.IsQRIBAN(iban) {
		return ""
	}
	return iban
}
