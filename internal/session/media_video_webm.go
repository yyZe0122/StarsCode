package session

import (
	"encoding/binary"
	"math"
	"math/bits"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type webmElements []byte

func webmUint(b []byte) uint64 {
	if len(b) > 8 {
		return 0
	}
	var value uint64
	for _, v := range b {
		value = value<<8 | uint64(v)
	}
	return value
}

// EBML IDs retain the marker bit. Sizes and block track numbers discard it.
func webmVInt(b []byte) (uint64, int) {
	if len(b) == 0 {
		return 0, 0
	}
	n := bits.LeadingZeros8(b[0]) + 1
	if n > 8 || n > len(b) {
		return 0, 0
	}
	return webmUint(b[:n]) ^ (1 << (7 * n)), n
}

func (elements *webmElements) next() (uint64, webmElements) {
	b := *elements
	value, n := webmVInt(b)
	if n == 0 || n > 4 {
		return 0, nil
	}
	id := value | 1<<(7*n)
	size, width := webmVInt(b[n:])
	if width == 0 {
		return 0, nil
	}
	b = b[n+width:]
	if size == 1<<(7*width)-1 {
		if id != 0x18538067 { // only the outer Segment may extend to EOF
			return 0, nil
		}
		size = uint64(len(b))
	}
	if size > uint64(len(b)) {
		return 0, nil
	}
	*elements = b[size:]
	return id, b[:size]
}

func (elements webmElements) child(name uint64) webmElements {
	var child webmElements
	for len(elements) > 0 {
		id, data := elements.next()
		if id == 0 || id == name && child != nil {
			return nil
		}
		if id == name {
			child = data
		}
	}
	return child
}

func webmDurationMS(data []byte) int64 {
	file := webmElements(data)
	id, header := file.next()
	if id != 0x1a45dfa3 || string(header.child(0x4282)) != "webm" { // EBML / DocType
		return 0
	}
	id, segment := file.next()
	if id != 0x18538067 || len(file) != 0 {
		return 0
	}
	info := segment.child(0x1549a966)
	var scale uint64
	var ticks float64
	for len(info) > 0 {
		id, body := info.next()
		switch id {
		case 0:
			return 0
		case 0x2ad7b1: // TimestampScale in nanoseconds
			if scale != 0 {
				return 0
			}
			scale = webmUint(body)
			if scale == 0 {
				return 0
			}
		case 0x4489: // Duration in segment ticks
			if ticks != 0 {
				return 0
			}
			switch len(body) {
			case 4:
				ticks = float64(math.Float32frombits(binary.BigEndian.Uint32(body)))
			case 8:
				ticks = math.Float64frombits(binary.BigEndian.Uint64(body))
			default:
				return 0
			}
			if ticks <= 0 {
				return 0
			}
		}
	}
	if scale == 0 {
		scale = 1_000_000
	}
	ms := ticks * float64(scale) / 1_000_000
	if !(ms > 0 && ms <= providerapi.MaxVideoDurationMS) { // rejects NaN and infinity
		return 0
	}
	track := webmVideoTrack(segment.child(0x1654ae6b))
	if track == 0 || !webmVideoData(segment, track) {
		return 0
	}
	return int64(math.Ceil(ms))
}

func webmVideoTrack(tracks webmElements) uint64 {
	var video uint64
	for entries := tracks; len(entries) > 0; {
		id, entry := entries.next()
		if id == 0 {
			return 0
		}
		if id == 0xae && webmUint(entry.child(0x83)) == 1 { // TrackEntry / TrackType
			video = webmUint(entry.child(0xd7))
			break
		}
	}
	if video == 0 {
		return 0
	}
	// A block cannot prove video data if an audio track uses the same
	// number. Check both declaration orders without allocating a track map.
	matches := 0
	for len(tracks) > 0 {
		id, entry := tracks.next()
		if id == 0 {
			return 0
		}
		if id != 0xae {
			continue
		}
		number := webmUint(entry.child(0xd7))
		if number == 0 || webmUint(entry.child(0x83)) == 0 {
			return 0
		}
		if number == video {
			matches++
		}
	}
	if matches != 1 {
		return 0
	}
	return video
}

func webmVideoData(segment webmElements, track uint64) bool {
	var found bool
	for len(segment) > 0 {
		id, cluster := segment.next()
		if id == 0 {
			return false
		}
		if id != 0x1f43b675 { // Cluster
			continue
		}
		for len(cluster) > 0 {
			id, block := cluster.next()
			switch id {
			case 0:
				return false
			case 0xa0: // BlockGroup / Block
				block = block.child(0xa1)
			case 0xa3: // SimpleBlock
			default:
				continue
			}
			number, n := webmVInt(block)
			if number == 0 || len(block) <= n+3 { // track, timestamp, flags, frame data
				return false
			}
			found = found || number == track
		}
	}
	return found
}
