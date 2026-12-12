// Package camt reads incoming payments from ISO 20022 bank files: camt.054
// (debit/credit notification) and camt.053 (statement), any version. Only
// booked credits with a structured creditor reference (QR reference or
// creditor reference) count; everything else is reported as skipped.
package camt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
)

// MaxSize is the largest file accepted (bank files are far smaller).
const MaxSize = 64 << 20

// Payment is one incoming payment.
type Payment struct {
	ID        string    // bank reference of the transaction, or a hash of its fields
	Reference string    // QR or creditor reference, without spaces
	Amount    int64     // Rappen
	Currency  string    // ISO 4217
	BookedOn  time.Time // booking date (00:00 UTC)
	Debtor    string    // name of the payer, if the bank sends it
	Account   string    // IBAN the payment was booked on, if the file names it
}

// Result is the content of one file.
type Result struct {
	Payments []Payment
	Skipped  []string // why entries or transactions were left out
}

type amount struct {
	Value string `xml:",chardata"`
	Ccy   string `xml:"Ccy,attr"`
}

type date struct {
	Dt   string `xml:"Dt"`
	DtTm string `xml:"DtTm"`
}

type status struct {
	Text  string `xml:",chardata"` // camt.05x.001.04 and older
	Cd    string `xml:"Cd"`        // .08 and newer
	Prtry string `xml:"Prtry"`
}

type tx struct {
	AcctSvcrRef string   `xml:"Refs>AcctSvcrRef"`
	Amt         *amount  `xml:"Amt"`
	TxAmt       *amount  `xml:"AmtDtls>TxAmt>Amt"`
	CdtDbtInd   string   `xml:"CdtDbtInd"`
	Refs        []string `xml:"RmtInf>Strd>CdtrRefInf>Ref"`
	RefTypes    []string `xml:"RmtInf>Strd>CdtrRefInf>Tp>CdOrPrtry>Prtry"`
	RefCodes    []string `xml:"RmtInf>Strd>CdtrRefInf>Tp>CdOrPrtry>Cd"`
	Debtor      string   `xml:"RltdPties>Dbtr>Nm"`
	DebtorPty   string   `xml:"RltdPties>Dbtr>Pty>Nm"`
}

type entry struct {
	Amt         amount `xml:"Amt"`
	CdtDbtInd   string `xml:"CdtDbtInd"`
	RvslInd     bool   `xml:"RvslInd"`
	Sts         status `xml:"Sts"`
	BookgDt     date   `xml:"BookgDt"`
	ValDt       date   `xml:"ValDt"`
	AcctSvcrRef string `xml:"AcctSvcrRef"`
	Txs         []tx   `xml:"NtryDtls>TxDtls"`
}

type report struct {
	IBAN    string  `xml:"Acct>Id>IBAN"`
	Entries []entry `xml:"Ntry"`
}

type document struct {
	Notifications []report `xml:"BkToCstmrDbtCdtNtfctn>Ntfctn"`
	Statements    []report `xml:"BkToCstmrStmt>Stmt"`
}

// Parse reads one camt.053 or camt.054 file.
func Parse(r io.Reader) (Result, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxSize+1))
	if err != nil {
		return Result{}, err
	}
	if len(data) > MaxSize {
		return Result{}, fmt.Errorf("file larger than %d MiB", MaxSize>>20)
	}
	var doc document
	if err := xml.Unmarshal(data, &doc); err != nil {
		return Result{}, fmt.Errorf("not a camt file: %w", err)
	}
	if len(doc.Notifications) == 0 && len(doc.Statements) == 0 {
		return Result{}, errors.New("not a camt.053 or camt.054 file (no statement or notification)")
	}
	var res Result
	i := 0
	for _, rep := range append(doc.Notifications, doc.Statements...) {
		account := strings.ToUpper(strings.ReplaceAll(clean(rep.IBAN, 42), " ", ""))
		for _, e := range rep.Entries {
			res.add(i, account, e)
			i++
		}
	}
	return res, nil
}

func (res *Result) skip(format string, args ...any) {
	res.Skipped = append(res.Skipped, fmt.Sprintf(format, args...))
}

func (res *Result) add(i int, account string, e entry) {
	name := fmt.Sprintf("entry %d", i+1)
	if ref := clean(e.AcctSvcrRef, 35); ref != "" {
		name += " (" + ref + ")"
	}
	reversedCredit := e.CdtDbtInd == "DBIT" && e.RvslInd
	if e.CdtDbtInd != "CRDT" && !reversedCredit {
		return // outgoing payments are of no interest
	}
	if st := clean(e.Sts.Cd+e.Sts.Prtry+e.Sts.Text, 8); st != "BOOK" {
		res.skip("%s: status %q, not booked", name, st)
		return
	}
	if e.Amt.Ccy != "CHF" {
		res.skip("%s: booked in %s", name, clean(e.Amt.Ccy, 3))
		return
	}
	switch {
	case reversedCredit:
		// The bank took back an incoming payment that may be imported.
		res.skip("%s: reversal of an incoming payment on %s, check the invoice by hand", name, accountName(account))
		return
	case e.RvslInd:
		res.skip("%s: reversal", name)
		return
	}
	booked, err := parseDate(e.BookgDt)
	if err != nil {
		if booked, err = parseDate(e.ValDt); err != nil {
			res.skip("%s: no booking date", name)
			return
		}
	}
	txs := e.Txs
	if len(txs) == 0 {
		// Without details the entry has no reference.
		res.skip("%s: no transaction details", name)
		return
	}
	for j, t := range txs {
		tname := fmt.Sprintf("%s, transaction %d", name, j+1)
		if t.CdtDbtInd != "" && t.CdtDbtInd != "CRDT" {
			continue
		}
		amt := t.Amt
		if amt == nil {
			amt = t.TxAmt
		}
		if amt == nil {
			if len(txs) > 1 {
				res.skip("%s: no amount", tname)
				continue
			}
			amt = &e.Amt
		}
		if amt.Ccy != "CHF" {
			res.skip("%s: currency %s", tname, clean(amt.Ccy, 3))
			continue
		}
		rappen, err := parseAmount(amt.Value)
		if err != nil {
			res.skip("%s: %v", tname, err)
			continue
		}
		if len(t.Refs) > 1 {
			res.skip("%s: CHF %s for %d references, check by hand", tname, billingAmount(rappen), len(t.Refs))
			continue
		}
		ref := ""
		if len(t.Refs) == 1 {
			ref = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(t.Refs[0]), " ", ""))
		}
		if ref == "" {
			res.skip("%s: CHF %s without a reference", tname, billingAmount(rappen))
			continue
		}
		if typ := clean(strings.Join(append(t.RefCodes, t.RefTypes...), ""), 35); typ != "" && typ != "QRR" && typ != "SCOR" {
			res.skip("%s: CHF %s with a reference of type %q", tname, billingAmount(rappen), typ)
			continue
		}
		if len(ref) > 27 || qrbill.ValidateQRReference(ref) != nil && qrbill.ValidateCreditorReference(ref) != nil {
			res.skip("%s: CHF %s, reference is not a valid QR or creditor reference", tname, billingAmount(rappen))
			continue
		}
		debtor := clean(t.Debtor+t.DebtorPty, 140)
		id := clean(t.AcctSvcrRef, 35)
		switch {
		case id != "":
		case clean(e.AcctSvcrRef, 35) != "":
			id = fmt.Sprintf("%s/%d", clean(e.AcctSvcrRef, 35), j+1)
		default:
			// No bank reference: the same fields in the same position give
			// the same ID, so a file imported twice is not counted twice.
			sum := sha256.Sum256([]byte(strings.Join([]string{
				booked.Format(time.DateOnly), strconv.FormatInt(rappen, 10), ref, debtor,
				strconv.Itoa(i), strconv.Itoa(j)}, "\x00")))
			id = "sha256:" + hex.EncodeToString(sum[:16])
		}
		res.Payments = append(res.Payments, Payment{ID: id, Reference: ref, Amount: rappen,
			Currency: amt.Ccy, BookedOn: booked, Debtor: debtor, Account: account})
	}
}

// clean removes control and format characters (a payer's name must not
// carry terminal escape sequences into "payments open") and cuts s to n
// characters.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

// accountName names the account of an entry for a message.
func accountName(iban string) string {
	if iban == "" {
		return "an account the file does not name"
	}
	return qrbill.FormatIBAN(iban)
}

// billingAmount formats Rappen as "12.30".
func billingAmount(rappen int64) string { return fmt.Sprintf("%d.%02d", rappen/100, rappen%100) }

func parseDate(d date) (time.Time, error) {
	if s := strings.TrimSpace(d.Dt); s != "" {
		return time.Parse(time.DateOnly, s)
	}
	if s := strings.TrimSpace(d.DtTm); len(s) >= 10 {
		return time.Parse(time.DateOnly, s[:10])
	}
	return time.Time{}, errors.New("no date")
}

// parseAmount turns "1234.5" into 123450 Rappen.
func parseAmount(s string) (int64, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > 2 || strings.Trim(whole+frac, "0123456789") != "" || len(whole) > 12 {
		return 0, fmt.Errorf("amount %q: not a positive amount with at most two decimals", s)
	}
	frac += strings.Repeat("0", 2-len(frac))
	n, err := strconv.ParseInt(whole+frac, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("amount %q: not a positive amount", s)
	}
	return n, nil
}
