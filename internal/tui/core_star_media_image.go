package tui

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
)

// A bounded luminance thumbnail works over SSH and in monochrome without
// sending binary payloads, file names or escape sequences to the terminal.
type starThumbnail struct {
	width, height int
	gray          *image.Gray
}

func decodeStarThumbnail(data []byte) *starThumbnail {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16_000_000/cfg.Height {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return nil
	}
	w, h := min(cfg.Width, 128), min(cfg.Height, 96)
	preview := image.NewGray(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			r, g, b, a := img.At((2*x+1)*cfg.Width/(2*w), (2*y+1)*cfg.Height/(2*h)).RGBA()
			// Composite transparency over white before computing luminance.
			preview.Pix[y*w+x] = byte(((299*r+587*g+114*b)/1000 + 65535 - a) >> 8)
		}
	}
	return &starThumbnail{width: cfg.Width, height: cfg.Height, gray: preview}
}

func (t *starThumbnail) lines(width int) []string {
	const ramp = " .:-=+*#%@"
	cols := max(1, min(width-2, 96, 64*t.width/t.height))
	rows := max(1, min(32, cols*t.height/(2*t.width)))
	lines := make([]string, 0, rows)
	for y := range rows {
		var line strings.Builder
		line.WriteByte('|')
		for x := range cols {
			v := t.gray.GrayAt(x*t.gray.Rect.Dx()/cols, y*t.gray.Rect.Dy()/rows).Y
			line.WriteByte(ramp[(255-int(v))*len(ramp)/256])
		}
		line.WriteByte('|')
		lines = append(lines, line.String())
	}
	return lines
}
