package session

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func videoTestMP4(ticks uint32, size int) []byte {
	box := func(name string, body []byte) []byte {
		header := binary.BigEndian.AppendUint32(nil, uint32(8+len(body)))
		return append(append(header, name...), body...)
	}
	mvhd := binary.BigEndian.AppendUint32(make([]byte, 12), 1000)
	mvhd = binary.BigEndian.AppendUint32(mvhd, ticks)
	handler := box("hdlr", append(make([]byte, 8), "vide"...))
	moov := box("moov", append(box("mvhd", mvhd), box("trak", box("mdia", handler))...))
	data := append(box("ftyp", []byte("isom\x00\x00\x00\x00")), moov...)
	data = append(data, "\x00\x00\x00\x00mdat"...)
	return append(data, make([]byte, size-len(data))...)
}

func videoTestWebM(ticks float64) []byte {
	data := []byte("\x1a\x45\xdf\xa3\x87\x42\x82\x84webm\x18\x53\x80\x67\xa9")
	data = append(data, "\x15\x49\xa9\x66\x8b\x44\x89\x88"...) // Info / Duration
	data = binary.BigEndian.AppendUint64(data, math.Float64bits(ticks))
	data = append(data, "\x16\x54\xae\x6b\x88\xae\x86\xd7\x81\x01\x83\x81\x01"...) // Track 1, video
	return append(data, "\x1f\x43\xb6\x75\x87\xa3\x85\x81\x00\x00\x80\x01"...)     // Cluster / SimpleBlock
}

func TestMediaVideoUpload(t *testing.T) {
	s := NewMemoryMediaStore()
	key := treeInputDigest([]byte("workspace"))
	data := videoTestMP4(60000, providerapi.MaxVideoBytes)
	sum := treeInputDigest(data)
	if _, err := s.BeginVideo(key, "", "video/mp4", len(data)+1, sum); err != ErrInvalidMedia {
		t.Fatal("oversize", err)
	}
	id, err := s.BeginVideo(key, "", "video/mp4", len(data), sum)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginVideo(key, testTreeID, "video/mp4", len(data), sum); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StageImage(key, "", "image/png", []byte(mediaTestPNG)); err != ErrMediaQuota {
		t.Fatal("upload bypassed image quota", err)
	}
	chunk := data[:videoChunkBytes]
	if _, err := s.ChunkVideo(key, testTreeID, id, 0, chunk); err != ErrMediaNotFound {
		t.Fatal("changed tree", err)
	}
	if _, err := s.ChunkVideo(key, "", id, videoChunkBytes, chunk); err != ErrInvalidMedia {
		t.Fatal("out of order", err)
	}
	for offset := 0; offset < len(data); offset += videoChunkBytes {
		end := offset + videoChunkBytes
		if next, err := s.ChunkVideo(key, "", id, offset, data[offset:end]); err != nil || next != end {
			t.Fatal("chunk", next, err)
		}
		if offset == 0 {
			if _, err := s.ChunkVideo(key, "", id, 0, chunk); err != ErrInvalidMedia {
				t.Fatal("duplicate", err)
			}
			if _, err := s.ChunkVideo(key, "", id, end, chunk[1:]); err != ErrInvalidMedia {
				t.Fatal("short chunk", err)
			}
			if _, err := s.CommitVideo(key, "", id); err != ErrInvalidMedia {
				t.Fatal("early commit", err)
			}
		}
	}
	if _, err := s.Staged(key, "", id); err != ErrMediaNotFound {
		t.Fatal("discoverable upload", err)
	}
	if _, err := s.Reserve(key, "", id); err != ErrMediaNotFound {
		t.Fatal("claimable upload", err)
	}
	if _, err := s.CommitVideo(treeInputDigest(nil), "", id); err != ErrMediaNotFound {
		t.Fatal("changed workspace", err)
	}
	ref, err := s.CommitVideo(key, "", id)
	if err != nil || ref.MediaID == id || ref.DurationMS != 60000 || ref.SHA256 != sum || len(s.items) != 2 {
		t.Fatal("commit", ref, err)
	}
	for _, used := range []string{id, ref.MediaID} {
		if _, err := s.CommitVideo(key, "", used); err != ErrMediaNotFound {
			t.Fatal("reused ID", err)
		}
	}
	claim := testMediaClaim(t, s, ref)
	bound, err := claim.Publish(testTreeID)
	if err != nil {
		t.Fatal(err)
	}
	claim.Seal()
	if got, err := s.Read(key, testTreeID, bound); err != nil || !bytes.Equal(got, data) {
		t.Fatal("read", err)
	}
	if _, err := s.ReserveGeneratedImage(key, testTreeID, []byte("RIFF....WEBP")); err != ErrMediaQuota {
		t.Fatal("bound video bypassed generation quota", err)
	}
	s.ForgetTree(key, testTreeID)
	if len(s.items) != 0 {
		t.Fatal("forgotten tree retained video slots")
	}
}

func TestMediaVideoExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewMemoryMediaStore()
		key, data := treeInputDigest(nil), videoTestWebM(1000.25)
		begin := func() string {
			id, err := s.BeginVideo(key, testTreeID, "video/webm", len(data), treeInputDigest(data))
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		id, delayed := begin(), begin()
		time.Sleep(9 * time.Minute)
		for _, upload := range []string{id, delayed} {
			if _, err := s.ChunkVideo(key, testTreeID, upload, 0, data); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.CommitVideo(key, "", id); err != ErrMediaNotFound {
			t.Fatal("removed tree restriction", err)
		}
		ref, err := s.CommitVideo(key, testTreeID, id)
		if err != nil || ref.DurationMS != 1001 {
			t.Fatal(ref, err)
		}
		time.Sleep(time.Minute)
		if _, err := s.CommitVideo(key, testTreeID, delayed); err != ErrMediaNotFound {
			t.Fatal("chunk extended expiry", err)
		}
		if staged, err := s.Staged(key, testTreeID, ref.MediaID); err != nil || staged != ref {
			t.Fatal("staged video expired early", err)
		}
		time.Sleep(9 * time.Minute)
		if _, err := s.Reserve(key, testTreeID, ref.MediaID); err != ErrMediaNotFound {
			t.Fatal("claim after expiry", err)
		}
	})
}

func TestMediaVideoRejectsInvalid(t *testing.T) {
	s := NewMemoryMediaStore()
	key := treeInputDigest(nil)
	mp4, webm := videoTestMP4(1000, 128), videoTestWebM(1000)
	for name, data := range map[string][]byte{
		"overlong":         videoTestMP4(60001, 128),
		"unknown":          videoTestMP4(0, 128),
		"brand":            bytes.Replace(mp4, []byte("isom"), []byte("fake"), 1),
		"audio":            bytes.Replace(mp4, []byte("vide"), []byte("soun"), 1),
		"empty":            mp4[:bytes.Index(mp4, []byte("mdat"))+4],
		"truncated":        mp4[:13],
		"digest":           mp4,
		"webm header":      bytes.Replace(webm, []byte("webm"), []byte("ebml"), 1),
		"webm audio":       bytes.Replace(webm, []byte("\x83\x81\x01"), []byte("\x83\x81\x02"), 1),
		"webm wrong track": bytes.Replace(webm, []byte("\xa3\x85\x81"), []byte("\xa3\x85\x82"), 1),
		"webm overlong":    videoTestWebM(60000.1),
		"webm unknown":     videoTestWebM(math.NaN()),
		"webm truncated":   webm[:len(webm)-1],
	} {
		mime, sum := "video/mp4", treeInputDigest(data)
		if data[0] == 0x1a {
			mime = "video/webm"
		}
		if name == "digest" {
			sum = key
		}
		id, err := s.BeginVideo(key, "", mime, len(data), sum)
		if err != nil {
			t.Fatal(name, err)
		}
		if _, err := s.ChunkVideo(key, "", id, 0, data); err != nil {
			t.Fatal(name, err)
		}
		if ref, err := s.CommitVideo(key, "", id); err != ErrInvalidMedia || ref.MediaID != "" || len(s.items) != 0 {
			t.Fatal(name, ref, err)
		}
	}
}
