package session

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestMediaGenerationClaim(t *testing.T) {
	s := NewMemoryMediaStore()
	key := treeInputDigest([]byte("workspace"))
	data := make([]byte, providerapi.MaxImageBytes)
	copy(data, "RIFF....WEBP")
	for _, invalid := range [][]byte{[]byte(mediaTestPNG), append(data, 0)} {
		if _, err := s.ReserveGeneratedImage(key, testTreeID, invalid); err != ErrInvalidMedia {
			t.Fatal("accepted invalid generation", err)
		}
	}
	for range 31 {
		if _, err := s.StageImage(key, "", "image/webp", data); err != nil {
			t.Fatal(err)
		}
	}
	claim, err := s.ReserveGeneratedImage(key, testTreeID, data)
	if err != nil {
		t.Fatal(err)
	}
	ref := claim.Ref()
	if _, err := s.Reserve(key, testTreeID, ref.MediaID); err != ErrMediaNotFound {
		t.Fatal("generation became claimable")
	}
	if _, err := s.StageImage(key, "", "image/png", []byte(mediaTestPNG)); err != ErrMediaQuota {
		t.Fatal("ordinary uploads bypassed generation quota")
	}
	data[0] = 0
	if got, err := claim.Publish(testTreeID); err != nil || got != ref {
		t.Fatal("private copy changed", err)
	}
	if _, err := s.Read(key, testTreeID, ref); err != nil {
		t.Fatal("private copy unavailable before commit", err)
	}
	claim.Release()
	if len(s.items) != 31 {
		t.Fatal("failed generation retained its slot")
	}
	if _, err := s.Staged(key, testTreeID, ref.MediaID); err != ErrMediaNotFound {
		t.Fatal("failed generation became an upload")
	}
}
