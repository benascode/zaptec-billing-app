package document

import (
	"fmt"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"

	"github.com/benascode/zaptec-billing-app/go/internal/i18n"
	"github.com/benascode/zaptec-billing-app/go/internal/qrbill"
)

// Layout of the payment part (Style Guide QR-bill): 210 x 105 mm at the
// bottom of an A4 page, receipt 62 mm wide on the left.
const (
	qrTop      = pageH - 105
	receiptW   = 62.0
	qrSize     = 46.0
	crossSize  = 7.0
	payX       = receiptW + 5
	infoX      = 118.0
	infoW      = pageW - 5 - infoX
	receiptTxW = receiptW - 10
)

// paymentPart draws receipt and payment part with the QR code for bill.
func (c *canvas) paymentPart(t i18n.T, b qrbill.Bill) {
	payload, err := b.Payload()
	if err != nil {
		c.check(err)
		return
	}
	// Separation lines (no perforation in a PDF) with the note above.
	c.pdf.SetStrokeColor(0, 0, 0)
	c.pdf.SetLineType("dashed")
	c.line(0, qrTop, pageW, qrTop, 0.2)
	c.line(receiptW, qrTop, receiptW, pageH, 0.2)
	c.pdf.SetLineType("solid")
	c.font(false, 7)
	note := t.S("qr.separate")
	c.text((pageW-c.width(note))/2, qrTop-3.5, note)

	// Receipt.
	c.font(true, 11)
	c.text(5, qrTop+5, t.S("qr.receipt"))
	y := qrTop + 12
	y = c.section(5, y, receiptTxW, 6, 8, t.S("qr.account"),
		append([]string{qrbill.FormatIBAN(b.IBAN)}, b.Creditor.PrintLines()...))
	if b.Reference != "" {
		y = c.section(5, y, receiptTxW, 6, 8, t.S("qr.reference"), []string{qrbill.FormatReference(b.Reference)})
	}
	if b.Debtor != nil {
		c.section(5, y, receiptTxW, 6, 8, t.S("qr.payable_by"), b.Debtor.PrintLines())
	}
	c.amount(t, 5, 17, qrTop+68, 6, 8, b)
	c.font(true, 6)
	c.textRight(receiptW-5, qrTop+82, t.S("qr.acceptance"))

	// Payment part.
	c.font(true, 11)
	c.text(payX, qrTop+5, t.S("qr.payment_part"))
	c.qrCode(payX, qrTop+17, payload)
	c.amount(t, payX, payX+14, qrTop+68, 8, 10, b)
	y = qrTop + 5
	y = c.section(infoX, y, infoW, 8, 10, t.S("qr.account"),
		append([]string{qrbill.FormatIBAN(b.IBAN)}, b.Creditor.PrintLines()...))
	if b.Reference != "" {
		y = c.section(infoX, y, infoW, 8, 10, t.S("qr.reference"), []string{qrbill.FormatReference(b.Reference)})
	}
	if b.Message != "" {
		y = c.section(infoX, y, infoW, 8, 10, t.S("qr.info"), []string{b.Message})
	}
	if b.Debtor != nil {
		c.section(infoX, y, infoW, 8, 10, t.S("qr.payable_by"), b.Debtor.PrintLines())
	}
}

// section writes a heading and its value lines (wrapped to w) and returns
// the y of the next section: one empty value line in between.
func (c *canvas) section(x, y, w, headPt, valPt float64, heading string, values []string) float64 {
	lineH := (valPt + 1) * ptMM
	c.font(true, headPt)
	c.text(x, y, heading)
	y += (headPt + 3) * ptMM
	c.font(false, valPt)
	for _, v := range values {
		for _, l := range c.wrap(v, w) {
			c.text(x, y, l)
			y += lineH
		}
	}
	return y + lineH
}

func (c *canvas) amount(t i18n.T, x, amountX, y, headPt, valPt float64, b qrbill.Bill) {
	c.font(true, headPt)
	c.text(x, y, t.S("qr.currency"))
	c.text(amountX, y, t.S("qr.amount"))
	y += (headPt + 3) * ptMM
	c.font(false, valPt)
	c.text(x, y, b.Currency)
	if b.Amount > 0 {
		c.text(amountX, y, qrbill.FormatAmount(b.Amount))
	}
}

// qrCode draws the QR code as vector modules (46 x 46 mm, error correction
// level M) with the Swiss cross in the centre.
func (c *canvas) qrCode(x, y float64, payload string) {
	code, err := qr.Encode(payload, qr.M, qr.Unicode)
	if err != nil {
		c.check(fmt.Errorf("QR code: %w", err))
		return
	}
	n := code.Bounds().Dx()
	m := qrSize / float64(n)
	c.pdf.SetFillColor(0, 0, 0)
	for row := range n {
		for col := 0; col < n; {
			if !isDark(code, col, row) {
				col++
				continue
			}
			// Merge horizontal runs into one rectangle.
			start := col
			for col < n && isDark(code, col, row) {
				col++
			}
			c.fillRect(x+float64(start)*m, y+float64(row)*m, float64(col-start)*m, m, 0, 0, 0)
		}
	}
	c.swissCross(x+(qrSize-crossSize)/2, y+(qrSize-crossSize)/2)
}

func isDark(code barcode.Barcode, x, y int) bool {
	r, _, _, _ := code.At(x, y).RGBA()
	return r < 0x8000
}

// swissCross draws the 7 x 7 mm Swiss cross: a white margin, a black
// square and a white cross in the proportions of the Swiss flag.
func (c *canvas) swissCross(x, y float64) {
	c.fillRect(x, y, crossSize, crossSize, 255, 255, 255)
	const border = 0.5
	inner := crossSize - 2*border
	c.fillRect(x+border, y+border, inner, inner, 0, 0, 0)
	unit := inner / 32 // flag: 32 units, cross arms 6 wide and 7 long
	armW, crossL := 6*unit, 20*unit
	cx, cy := x+crossSize/2, y+crossSize/2
	c.fillRect(cx-armW/2, cy-crossL/2, armW, crossL, 255, 255, 255)
	c.fillRect(cx-crossL/2, cy-armW/2, crossL, armW, 255, 255, 255)
}
