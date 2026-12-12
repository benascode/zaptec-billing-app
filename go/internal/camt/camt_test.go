package camt

import (
	"os"
	"strings"
	"testing"
)

func parseFile(t *testing.T, name string) Result {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	res, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestNotification(t *testing.T) {
	res := parseFile(t, "camt054.xml")
	if len(res.Payments) != 2 {
		t.Fatalf("payments %+v", res.Payments)
	}
	p := res.Payments[0]
	if p.ID != "T-1" || p.Reference != "000000000000000000012026118" || p.Amount != 400 || p.Debtor != "Anna Muster" ||
		p.BookedOn.Format("2006-01-02") != "2026-12-04" {
		t.Errorf("first %+v", p)
	}
	if q := res.Payments[1]; q.ID != "E-1/2" || q.Reference != "RF10000004202611" || q.Amount != 410 {
		t.Errorf("second %+v", q)
	}
	// Reversal and pending entry skipped, debit ignored silently.
	if len(res.Skipped) != 2 || !strings.Contains(res.Skipped[0], "reversal") || !strings.Contains(res.Skipped[1], "PDNG") {
		t.Errorf("skipped %q", res.Skipped)
	}
}

func TestStatement(t *testing.T) {
	res := parseFile(t, "camt053.xml")
	if len(res.Payments) != 1 {
		t.Fatalf("payments %+v", res.Payments)
	}
	p := res.Payments[0]
	if p.Amount != 395 || p.Debtor != "Beat Beispiel" || p.BookedOn.Format("2006-01-02") != "2026-12-10" ||
		!strings.HasPrefix(p.ID, "sha256:") {
		t.Errorf("payment %+v", p)
	}
	if again := parseFile(t, "camt053.xml"); again.Payments[0].ID != p.ID {
		t.Error("ID is not stable")
	}
	if len(res.Skipped) != 2 || !strings.Contains(res.Skipped[0], "EUR") || !strings.Contains(res.Skipped[1], "without a reference") {
		t.Errorf("skipped %q", res.Skipped)
	}
}

func TestRejects(t *testing.T) {
	for name, in := range map[string]string{
		"not xml":   "hello",
		"other xml": `<Document xmlns="urn:iso:std:iso:20022:tech:xsd:pain.001.001.09"><CstmrCdtTrfInitn/></Document>`,
		"entity":    `<!DOCTYPE d [<!ENTITY x SYSTEM "file:///etc/passwd">]><Document><BkToCstmrStmt><Stmt><Ntry>&x;</Ntry></Stmt></BkToCstmrStmt></Document>`,
		"too large": "<Document>" + strings.Repeat(" ", MaxSize) + "</Document>",
	} {
		if _, err := Parse(strings.NewReader(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]int64{"4": 400, "4.1": 410, "4.05": 405, " 1234.50 ": 123450} {
		if got, err := parseAmount(in); err != nil || got != want {
			t.Errorf("parseAmount(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "0", "-1", "1.234", "1,50", "abc", ".5"} {
		if _, err := parseAmount(bad); err == nil {
			t.Errorf("parseAmount(%q): no error", bad)
		}
	}
}

func TestHostileFields(t *testing.T) {
	doc := `<Document><BkToCstmrDbtCdtNtfctn><Ntfctn><Ntry><Amt Ccy="CHF">1.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>
<BookgDt><Dt>2026-12-04</Dt></BookgDt><AcctSvcrRef>E&#x9b;31m</AcctSvcrRef><NtryDtls>
<TxDtls><Amt Ccy="CHF">0.60</Amt><RltdPties><Dbtr><Nm>Eve&#x9b;2J&#x202e;txt.exe&#x200e;</Nm></Dbtr></RltdPties><RmtInf><Strd><CdtrRefInf><Ref>RF18539007547034</Ref></CdtrRefInf></Strd></RmtInf></TxDtls>
<TxDtls><Amt Ccy="CHF">0.40</Amt><RmtInf><Strd><CdtrRefInf><Ref>RF18;DROP</Ref></CdtrRefInf></Strd></RmtInf></TxDtls>
</NtryDtls></Ntry></Ntfctn></BkToCstmrDbtCdtNtfctn></Document>`
	res, err := Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Payments) != 1 || res.Payments[0].Debtor != "Eve2Jtxt.exe" || res.Payments[0].ID != "E31m/1" {
		t.Errorf("payments %+v", res.Payments)
	}
	if len(res.Skipped) != 1 || !strings.Contains(res.Skipped[0], "not a valid QR or creditor reference") {
		t.Errorf("skipped %q", res.Skipped)
	}
	for _, s := range append(res.Skipped, res.Payments[0].Debtor, res.Payments[0].ID) {
		if strings.ContainsAny(s, "\u009b\u202e\u200e") {
			t.Errorf("control character left in %q", s)
		}
	}
}

func TestReviewCases(t *testing.T) {
	entry := func(body string) string {
		return `<Ntry><Amt Ccy="CHF">5.00</Amt>` + body + `<BookgDt><Dt>2026-12-04</Dt></BookgDt><AcctSvcrRef>X</AcctSvcrRef>
<NtryDtls><TxDtls><Refs><AcctSvcrRef>T</AcctSvcrRef></Refs><RmtInf><Strd><CdtrRefInf><Ref>RF18539007547034</Ref></CdtrRefInf></Strd></RmtInf></TxDtls></NtryDtls></Ntry>`
	}
	doc := `<Document><BkToCstmrStmt><Stmt><Acct><Id><IBAN>CH56 0483 5012 3456 7800 9</IBAN></Id></Acct>` +
		entry(`<CdtDbtInd>CRDT</CdtDbtInd><Sts><Prtry>BOOK</Prtry></Sts>`) + // proprietary status: imported
		entry(`<CdtDbtInd>DBIT</CdtDbtInd><RvslInd>true</RvslInd><Sts><Cd>BOOK</Cd></Sts>`) + // reversal of a credit
		entry(`<CdtDbtInd>CRDT</CdtDbtInd>`) + // no status
		strings.Replace(entry(`<CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>`), `Ccy="CHF"`, `Ccy="EUR"`, 1) +
		strings.Replace(entry(`<CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>`), `</CdtrRefInf>`, `</CdtrRefInf><CdtrRefInf><Ref>RF18539007547034</Ref></CdtrRefInf>`, 1) +
		strings.Replace(entry(`<CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>`), `RF18539007547034`, `RF19539007547034`, 1) +
		strings.Replace(entry(`<CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>`), `<CdtrRefInf>`, `<CdtrRefInf><Tp><CdOrPrtry><Prtry>ISR Reference</Prtry></CdOrPrtry></Tp>`, 1) +
		entry(`<CdtDbtInd>DBIT</CdtDbtInd><RvslInd>true</RvslInd><Sts><Cd>PDNG</Cd></Sts>`) + // pending reversal: only "not booked"
		`</Stmt></BkToCstmrStmt></Document>`
	res, err := Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Payments) != 1 || res.Payments[0].Account != "CH5604835012345678009" {
		t.Fatalf("payments %+v", res.Payments)
	}
	want := []string{"reversal of an incoming payment", `status "", not booked`, "booked in EUR", "for 2 references", "not a valid QR or creditor reference", `type "ISR Reference"`, `status "PDNG"`}
	if len(res.Skipped) != len(want) {
		t.Fatalf("skipped %q", res.Skipped)
	}
	for i, w := range want {
		if !strings.Contains(res.Skipped[i], w) {
			t.Errorf("skipped[%d] = %q, want %q", i, res.Skipped[i], w)
		}
	}
}
