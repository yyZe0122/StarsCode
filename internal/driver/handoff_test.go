package driver

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
)

func TestHandoffIndependentLimits(t *testing.T) {
	body := strings.Repeat("<", 5<<20)
	input := strings.Repeat("&", 1<<20)
	h, err := NewHandoff(body)
	if err != nil || h.Bytes() != len(body) || !ValidHandoffInput(input) || ValidHandoffInput(input+"x") {
		t.Fatal("history and new input must have independent limits", err)
	}
	for _, invalid := range []string{body + "x", " \t\n", "\xff", "文" + body[2:]} {
		if _, err := NewHandoff(invalid); err != InvalidHandoff || ValidHandoffInput(invalid) {
			t.Fatal("accepted invalid handoff text", len(invalid))
		}
	}
	line, err := json.Marshal(h.UserMessage(input))
	if err != nil || MaxHandoffLineBytes != 37<<20 || len(line)+1 <= 36<<20 || len(line)+1 > MaxHandoffLineBytes {
		t.Fatal("sixfold JSON expansion", len(line), err)
	}
}

func TestHandoffEchoLineIncludesLF(t *testing.T) {
	text := strings.Repeat("x", MaxHandoffLineBytes)
	for _, size := range []int{MaxHandoffLineBytes - 1, MaxHandoffLineBytes} {
		r := bufio.NewReaderSize(strings.NewReader(text[:size]+"\nnext\n"), 1<<20)
		part, err := r.ReadSlice('\n')
		if err != bufio.ErrBufferFull {
			t.Fatal(err)
		}
		line, err := ReadHandoffLine(r, part)
		if size == MaxHandoffLineBytes {
			if err != bufio.ErrBufferFull {
				t.Fatal("accepted over-limit line", err)
			}
			continue
		}
		next, nextErr := r.ReadString('\n')
		if err != nil || len(line) != MaxHandoffLineBytes || line[size] != '\n' || nextErr != nil || next != "next\n" {
			t.Fatal(len(line), err, next, nextErr)
		}
	}
}
