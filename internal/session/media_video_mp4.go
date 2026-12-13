package session

import (
	"encoding/binary"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// A box is bounded by its immediate parent. Only a final mdat can run to EOF.
type mp4Boxes []byte

func (boxes *mp4Boxes) next() (string, mp4Boxes) {
	b := *boxes
	if len(b) < 8 {
		return "", nil
	}
	kind := string(b[4:8])
	size, header := uint64(binary.BigEndian.Uint32(b)), 8
	switch size {
	case 0:
		if kind != "mdat" {
			return "", nil
		}
		size = uint64(len(b))
	case 1:
		if len(b) < 16 {
			return "", nil
		}
		size, header = binary.BigEndian.Uint64(b[8:]), 16
	}
	if size < uint64(header) || size > uint64(len(b)) {
		return "", nil
	}
	*boxes = b[size:]
	return kind, b[header:size]
}

// child requires a single matching box and well-framed siblings.
func (boxes mp4Boxes) child(name string) mp4Boxes {
	var child mp4Boxes
	for len(boxes) > 0 {
		kind, data := boxes.next()
		if kind == "" || kind == name && child != nil {
			return nil
		}
		if kind == name {
			child = data
		}
	}
	return child
}

func mp4Brand(b []byte) bool {
	if len(b) < 8 || len(b)%4 != 0 {
		return false
	}
	for i := 0; i < len(b); i += 4 {
		if i == 4 { // minor_version
			continue
		}
		switch string(b[i : i+4]) {
		case "isom", "iso2", "iso3", "iso4", "iso5", "iso6", "iso7", "iso8", "iso9", "mp41", "mp42", "avc1", "M4V ":
			return true
		}
	}
	return false
}

func mp4DurationMS(data []byte) int64 {
	boxes := mp4Boxes(data)
	kind, brand := boxes.next()
	if kind != "ftyp" || !mp4Brand(brand) {
		return 0
	}
	var movie mp4Boxes
	var media bool
	for len(boxes) > 0 {
		kind, body := boxes.next()
		switch kind {
		case "", "ftyp":
			return 0
		case "moov":
			if movie != nil {
				return 0
			}
			movie = body
		case "mdat":
			media = media || len(body) > 0
		}
	}
	var header mp4Boxes
	var video bool
	for len(movie) > 0 {
		kind, body := movie.next()
		switch kind {
		case "":
			return 0
		case "mvhd":
			if header != nil {
				return 0
			}
			header = body
		case "trak":
			handler := body.child("mdia").child("hdlr")
			if len(handler) < 12 || handler[0] != 0 {
				return 0
			}
			video = video || string(handler[8:12]) == "vide"
		}
	}
	if !video || !media {
		return 0
	}
	var scale, ticks uint64
	switch {
	case len(header) >= 20 && header[0] == 0:
		scale = uint64(binary.BigEndian.Uint32(header[12:]))
		ticks = uint64(binary.BigEndian.Uint32(header[16:]))
		if ticks == 0xffffffff { // unspecified duration
			return 0
		}
	case len(header) >= 32 && header[0] == 1:
		scale = uint64(binary.BigEndian.Uint32(header[20:]))
		ticks = binary.BigEndian.Uint64(header[24:])
	default:
		return 0
	}
	// Bound the 64-bit duration before multiplying or rounding.
	if scale == 0 || ticks > scale*providerapi.MaxVideoDurationMS/1000 {
		return 0
	}
	return int64((ticks*1000 + scale - 1) / scale)
}
