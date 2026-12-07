// Package document renders the PDFs: the monthly invoice with its Swiss
// QR-bill payment part and the annual report. Text is set in Liberation
// Sans (embedded, SIL Open Font License), one of the fonts the QR-bill
// style guide allows.
package document

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/signintech/gopdf"
)

var (
	//go:embed fonts/LiberationSans-Regular.ttf
	fontRegular []byte
	//go:embed fonts/LiberationSans-Bold.ttf
	fontBold []byte
)

const (
	pageW = 210.0 // A4 in mm
	pageH = 297.0
	ptMM  = 25.4 / 72 // one typographic point in mm
)

// canvas wraps gopdf in millimetres and keeps the first error, so drawing
// code reads top to bottom without an error check per call.
type canvas struct {
	pdf *gopdf.GoPdf
	err error
}

func newCanvas(title string, created time.Time) *canvas {
	pdf := &gopdf.GoPdf{}
	pdf.Start(gopdf.Config{PageSize: *gopdf.PageSizeA4, Unit: gopdf.UnitMM})
	pdf.SetInfo(gopdf.PdfInfo{Title: title, Creator: "zaptecctl", CreationDate: created})
	c := &canvas{pdf: pdf}
	c.check(pdf.AddTTFFontData("sans", fontRegular))
	c.check(pdf.AddTTFFontData("sans-bold", fontBold))
	pdf.AddPage()
	return c
}

func (c *canvas) check(err error) {
	if err != nil && c.err == nil {
		c.err = err
	}
}

func (c *canvas) font(bold bool, size float64) {
	family := "sans"
	if bold {
		family = "sans-bold"
	}
	c.check(c.pdf.SetFont(family, "", size))
}

// text writes s with its top-left corner at (x, y).
func (c *canvas) text(x, y float64, s string) {
	c.pdf.SetXY(x, y)
	c.check(c.pdf.Cell(nil, s))
}

// textRight writes s so that it ends at x.
func (c *canvas) textRight(x, y float64, s string) {
	w := c.width(s)
	c.text(x-w, y, s)
}

func (c *canvas) width(s string) float64 {
	w, err := c.pdf.MeasureTextWidth(s)
	c.check(err)
	return w
}

// lines writes several lines starting at y with the given line height (mm)
// and returns the y below the last line.
func (c *canvas) lines(x, y, lineH float64, ss ...string) float64 {
	for _, s := range ss {
		c.text(x, y, s)
		y += lineH
	}
	return y
}

// wrap splits s into lines no wider than w.
func (c *canvas) wrap(s string, w float64) []string {
	if s == "" {
		return nil
	}
	out, err := c.pdf.SplitTextWithWordWrap(s, w)
	c.check(err)
	return out
}

func (c *canvas) fillRect(x, y, w, h float64, r, g, b uint8) {
	c.pdf.SetFillColor(r, g, b)
	c.pdf.RectFromUpperLeftWithStyle(x, y, w, h, "F")
}

func (c *canvas) line(x1, y1, x2, y2, width float64) {
	c.pdf.SetLineWidth(width)
	c.pdf.Line(x1, y1, x2, y2)
}

// logo places a PNG or JPEG file with the given width, keeping its aspect
// ratio. An empty path draws nothing.
func (c *canvas) logo(path string, x, y, w, maxH float64) {
	if path == "" {
		return
	}
	data, err := os.ReadFile(path) // #nosec G304 -- path is the operator's LOGO_FILE setting
	if err != nil {
		c.check(fmt.Errorf("logo: %w", err))
		return
	}
	img, err := gopdf.ImageHolderByBytes(data)
	if err != nil {
		c.check(fmt.Errorf("logo %s: %w", path, err))
		return
	}
	iw, ih, err := imageSize(data)
	if err != nil {
		c.check(fmt.Errorf("logo %s: %w", path, err))
		return
	}
	h := w * ih / iw
	if h > maxH {
		h, w = maxH, maxH*iw/ih
	}
	c.check(c.pdf.ImageByHolder(img, x, y, &gopdf.Rect{W: w, H: h}))
}

func (c *canvas) bytes() ([]byte, error) {
	if c.err != nil {
		return nil, c.err
	}
	b, err := c.pdf.GetBytesPdfReturnErr()
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		return nil, errors.New("empty PDF")
	}
	return b, nil
}
