package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) Getenv {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

// valid holds a complete configuration with the public SIX example data.
func valid() map[string]string {
	return map[string]string{
		"ZAPTEC_USERNAME": "user@example.com", "ZAPTEC_PASSWORD": "secret", "ZAPTEC_INSTALLATION_ID": "00000000-0000-0000-0000-000000000001",
		"POSTGRES_DB": "zaptec", "POSTGRES_USER": "zaptec", "POSTGRES_PASSWORD": "pw", "POSTGRES_HOST": "db",
		"SMTP_HOST": "smtp.example.com", "SMTP_USERNAME": "billing@example.com", "SMTP_PASSWORD": "pw", "MAIL_FROM": "billing@example.com",
		"TARIFF_CHF_PER_KWH": "0.3277", "VAT_PERCENT": "8.1", "TARIFF_NAME": "Hochtarif",
		"CREDITOR_NAME": "Robert Schneider AG", "CREDITOR_STREET": "Rue du Lac", "CREDITOR_BUILDING_NUMBER": "1268",
		"CREDITOR_POSTCODE": "2501", "CREDITOR_TOWN": "Biel", "CREDITOR_IBAN": "CH44 3199 9123 0008 8901 2",
		"DEBTOR_STREET": "Grosse Marktgasse", "DEBTOR_BUILDING_NUMBER": "28", "DEBTOR_POSTCODE": "9400", "DEBTOR_TOWN": "Rorschach",
		"INVOICE_PLACE": "Biel", "REPORT_TO": "admin@example.com",
	}
}

func TestDefaultsAndValid(t *testing.T) {
	c, err := LoadFrom(env(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if c.Location.String() != "Europe/Zurich" || c.SMTP.Port != 587 || c.Schedule.CollectEvery != time.Hour ||
		c.Schedule.InvoiceDay != 1 || c.Schedule.InvoiceAt != (Clock{6, 0}) || c.Zaptec.HistoryMonths != 13 || c.DryRun {
		t.Errorf("unexpected defaults: %+v", c)
	}
	for name, check := range map[string]func() error{
		"zaptec": c.NeedZaptec, "invoice": c.NeedInvoice, "report": c.NeedReport,
	} {
		if err := check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	pc, err := c.PoolConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cc := pc.ConnConfig; cc.Host != "db" || cc.Port != 5432 || cc.Database != "zaptec" || cc.User != "zaptec" || cc.Password != "pw" {
		t.Errorf("pool config %s:%d/%s user %s", cc.Host, cc.Port, cc.Database, cc.User)
	}
}

func TestFormatErrors(t *testing.T) {
	for k, v := range map[string]string{
		"TZ": "Mars/Base", "DRY_RUN": "maybe", "SMTP_PORT": "x", "COLLECT_INTERVAL": "10s",
		"INVOICE_DAY": "29", "INVOICE_TIME": "6 Uhr", "TARIFF_CHF_PER_KWH": "abc", "ZAPTEC_HISTORY_MONTHS": "0",
	} {
		m := valid()
		m[k] = v
		if _, err := LoadFrom(env(m)); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q: error %v", k, v, err)
		}
	}
}

func TestRequiredSettings(t *testing.T) {
	tests := []struct {
		drop  string
		check func(*Config) error
	}{
		{"ZAPTEC_PASSWORD", (*Config).NeedZaptec},
		{"SMTP_HOST", (*Config).NeedInvoice},
		{"TARIFF_CHF_PER_KWH", (*Config).NeedInvoice},
		{"CREDITOR_IBAN", (*Config).NeedInvoice},
		{"DEBTOR_TOWN", (*Config).NeedInvoice},
		{"INVOICE_PLACE", (*Config).NeedInvoice},
		{"REPORT_TO", (*Config).NeedReport},
		{"VAT_PERCENT", (*Config).NeedReport},
	}
	for _, tc := range tests {
		m := valid()
		delete(m, tc.drop)
		c, err := LoadFrom(env(m))
		if err != nil {
			t.Fatal(err)
		}
		if err := tc.check(c); err == nil {
			t.Errorf("without %s: no error", tc.drop)
		}
	}
}

func TestDryRunNeedsNoMail(t *testing.T) {
	m := valid()
	for _, k := range []string{"SMTP_HOST", "SMTP_USERNAME", "SMTP_PASSWORD", "MAIL_FROM"} {
		delete(m, k)
	}
	m["DRY_RUN"] = "true"
	c, err := LoadFrom(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.NeedInvoice(); err != nil {
		t.Errorf("dry run: %v", err)
	}
}

func TestDatabaseURLWins(t *testing.T) {
	m := valid()
	m["DATABASE_URL"] = "postgres://a:b@elsewhere:6543/x?sslmode=disable"
	c, _ := LoadFrom(env(m))
	pc, err := c.PoolConfig()
	if err != nil {
		t.Fatal(err)
	}
	if pc.ConnConfig.Host != "elsewhere" || pc.ConnConfig.Port != 6543 {
		t.Errorf("got %s:%d", pc.ConnConfig.Host, pc.ConnConfig.Port)
	}
	m["DATABASE_URL"] = "postgres://a:secret@[bad"
	c, _ = LoadFrom(env(m))
	if _, err := c.PoolConfig(); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("bad URL: %v", err)
	}
}

func TestZaptecURLMustBeHTTPS(t *testing.T) {
	m := valid()
	m["ZAPTEC_API_URL"] = "http://api.zaptec.com"
	if _, err := LoadFrom(env(m)); err == nil {
		t.Error("http URL accepted")
	}
}

func TestPostgresTLSUsesHost(t *testing.T) {
	m := valid()
	m["POSTGRES_SSLMODE"] = "verify-full"
	m["POSTGRES_PASSWORD"] = "p@ss/word?"
	c, _ := LoadFrom(env(m))
	pc, err := c.PoolConfig()
	if err != nil {
		t.Fatal(err)
	}
	cc := pc.ConnConfig
	if cc.TLSConfig == nil || cc.TLSConfig.ServerName != "db" || len(cc.Fallbacks) != 0 || cc.Password != "p@ss/word?" {
		t.Errorf("TLS %+v fallbacks %d password %q", cc.TLSConfig, len(cc.Fallbacks), cc.Password)
	}
}

func TestTariffSchedule(t *testing.T) {
	m := valid()
	delete(m, "TARIFF_CHF_PER_KWH")
	m["TARIFF_SCHEDULE"] = "2027-04-01=0.2120, 2026-10-01=0.2642 2027-01-01=0.2574,2027-10-01=0.2574"
	c, err := LoadFrom(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.NeedInvoice(); err != nil {
		t.Fatal(err)
	}
	p := c.Billing.Tariff.Prices
	if len(p) != 4 || p[0].From.Format(time.RFC3339) != "2026-10-01T00:00:00+02:00" || p[2].PerKWh.FloatString(4) != "0.2120" {
		t.Errorf("prices %+v", p)
	}
	for v, want := range map[string]string{
		"2027-01-01=0.2574,2027-01-01=0.3": "twice",
		"2027-01-01":                       "YYYY-MM-DD=price",
		"2027-13-01=0.2":                   "YYYY-MM-DD=price",
		"2027-01-01=-1":                    "positive",
		"2027-01-01=0.2,2027-03-05=0.3,2027-03-10=0.4,2027-03-20=0.5": "do not fit",
		"2027-03-05=0.3,2027-03-10=0.4,2027-03-20=0.5":                "",
	} {
		m["TARIFF_SCHEDULE"] = v
		_, err := LoadFrom(env(m))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: error %v, want %q", v, err, want)
		}
	}
	m["TARIFF_SCHEDULE"] = "2027-01-01=0.2574"
	m["TARIFF_CHF_PER_KWH"] = "0.3"
	if _, err := LoadFrom(env(m)); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("both set: %v", err)
	}
}

func TestPaymentReferenceSettings(t *testing.T) {
	m := valid()
	m["PAYMENT_REFERENCE"] = "21 00000 00003 13947 14300 09017"
	if _, err := LoadFrom(env(m)); err == nil || !strings.Contains(err.Error(), "no longer used") {
		t.Errorf("old PAYMENT_REFERENCE: %v", err)
	}
	delete(m, "PAYMENT_REFERENCE")
	for _, tc := range []struct {
		iban, prefix string
		ok           bool
	}{
		{"CH44 3199 9123 0008 8901 2", "123456789012", true}, // QR: 12 + 8 + 6
		{"CH44 3199 9123 0008 8901 2", "1234567890123", false},
		{"CH58 0079 1123 0008 8901 2", "123456789", true}, // SCOR: 9 + 6 + 6
		{"CH58 0079 1123 0008 8901 2", "1234567890", false},
		{"CH58 0079 1123 0008 8901 2", "12a", false},
	} {
		m["CREDITOR_IBAN"], m["PAYMENT_REFERENCE_PREFIX"] = tc.iban, tc.prefix
		c, err := LoadFrom(env(m))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.NeedInvoice(); (err == nil) != tc.ok {
			t.Errorf("%s / %s: %v", tc.iban, tc.prefix, err)
		}
	}
}

func TestInstallations(t *testing.T) {
	m := valid()
	delete(m, "ZAPTEC_INSTALLATION_ID")
	m["ZAPTEC_INSTALLATION_IDS"] = "a, b c"
	c, err := LoadFrom(env(m))
	if err != nil || len(c.Zaptec.InstallationIDs) != 3 || c.NeedZaptec() != nil {
		t.Errorf("ids %v, %v", c.Zaptec.InstallationIDs, err)
	}
	m["ZAPTEC_INSTALLATION_IDS"] = "a,a"
	if _, err := LoadFrom(env(m)); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("duplicate: %v", err)
	}
	m["ZAPTEC_INSTALLATION_ID"], m["ZAPTEC_INSTALLATION_IDS"] = "a", "b"
	if _, err := LoadFrom(env(m)); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("both: %v", err)
	}
	delete(m, "ZAPTEC_INSTALLATION_ID")
	delete(m, "ZAPTEC_INSTALLATION_IDS")
	c, _ = LoadFrom(env(m))
	if err := c.NeedZaptec(); err == nil {
		t.Error("no installation: no error")
	}
}

func TestLanguages(t *testing.T) {
	m := valid()
	c, err := LoadFrom(env(m))
	if err != nil || c.Billing.Language.Lang() != "de" || c.LanguageFor("x@example.com").Lang() != "de" {
		t.Fatalf("default language: %v", err)
	}
	m["INVOICE_LANGUAGE"] = "it"
	m["USER_LANGUAGES"] = "Anne@Example.com=FR, bob@example.com=en"
	c, err = LoadFrom(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if c.LanguageFor(" anne@example.com").Lang() != "fr" || c.LanguageFor("bob@example.com").Lang() != "en" ||
		c.LanguageFor("carla@example.com").Lang() != "it" {
		t.Error("user languages not applied")
	}
	for k, v := range map[string]string{"INVOICE_LANGUAGE": "rm", "USER_LANGUAGES": "anne@example.com:fr"} {
		m := valid()
		m[k] = v
		if _, err := LoadFrom(env(m)); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q: %v", k, v, err)
		}
	}
}

func TestPaymentAccount(t *testing.T) {
	for _, tc := range []struct{ iban, account, want string }{
		{"CH44 3199 9123 0008 8901 2", "", ""}, // QR-IBAN: booked on another IBAN
		{"CH44 3199 9123 0008 8901 2", "ch56 0483 5012 3456 7800 9", "CH5604835012345678009"},
		{"CH58 0079 1123 0008 8901 2", "", "CH5800791123000889012"},
	} {
		m := valid()
		m["CREDITOR_IBAN"], m["PAYMENT_ACCOUNT_IBAN"] = tc.iban, tc.account
		c, err := LoadFrom(env(m))
		if err != nil || c.PaymentAccount() != tc.want {
			t.Errorf("%+v: %q, %v", tc, c.PaymentAccount(), err)
		}
	}
	m := valid()
	m["PAYMENT_ACCOUNT_IBAN"] = "CH00 1234 5678"
	if _, err := LoadFrom(env(m)); err == nil || !strings.Contains(err.Error(), "PAYMENT_ACCOUNT_IBAN") || strings.Contains(err.Error(), "5678") {
		t.Errorf("invalid account: %v", err)
	}
	m = valid()
	m["USER_LANGUAGES"] = "a@example.com=frsecret@example.com=it"
	if _, err := LoadFrom(env(m)); err == nil || strings.Contains(err.Error(), "secret@example.com") {
		t.Errorf("address in error: %v", err)
	}
}
