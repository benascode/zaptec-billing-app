package document

import (
	"bytes"
	"image"
	_ "image/jpeg" // logo formats
	_ "image/png"
)

func imageSize(data []byte) (w, h float64, err error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, err
	}
	return float64(cfg.Width), float64(cfg.Height), nil
}
