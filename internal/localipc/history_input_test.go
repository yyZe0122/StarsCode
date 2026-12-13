package localipc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHistoryInputReadParams(t *testing.T) {
	p := HistoryInputReadParams{
		Workspace: "/工作区", TreeID: testTree, RunID: otherTree, TaskID: testTree,
		AdmissionSeq: 1, HeadSeq: 9223372036854775807, Offset: 0,
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	decode := func(raw string) (HistoryInputReadParams, error) {
		o, err := parseObject([]byte(raw))
		if err != nil {
			return HistoryInputReadParams{}, err
		}
		return decodeHistoryInputReadParams(o)
	}
	if got, err := decode(string(raw)); err != nil || got != p {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	for _, change := range [][2]string{
		{`"/工作区"`, `"\ud800"`}, {`"tree_id"`, `"Tree_ID"`}, {otherTree, "bad"},
		{`"task_id"`, `"ref"`}, {`"1"`, "1"}, {`"1"`, `"01"`}, {`"1"`, `"0"`},
		{"9223372036854775807", "9223372036854775808"}, {`"head_seq"`, `"admission_seq"`},
		{`,"offset":0`, ""}, {`:0}`, `:"0"}`}, {`:0}`, `:null}`}, {`:0}`, `:0.5}`}, {`:0}`, `:-1}`},
		{`}`, `,"ref":{}}`}, {`}`, `,"offset":1}`},
	} {
		bad := strings.Replace(string(raw), change[0], change[1], 1)
		if !json.Valid([]byte(bad)) {
			t.Fatalf("bad fixture %s", bad)
		}
		if _, err := decode(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestHistoryInputReadResult(t *testing.T) {
	for _, v := range []HistoryInputReadResult{
		{strings.Repeat("<", 64<<10), 65537, false}, {"界", 65540, true}, {"", 65540, true},
	} {
		envelope, err := json.Marshal(Result{RequestID: strings.Repeat("q", maxRequestID), Value: v})
		if err != nil || len(envelope)+len(`"kind":"result",`)+frameHeaderSize > RootHistoryFrameBytes {
			t.Fatalf("chunk result: %d bytes, %v", len(envelope), err)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		o, err := parseObject(raw)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeHistoryInputReadResult(o)
		p := HistoryInputReadParams{Offset: v.NextOffset - len(v.Text)}
		if err != nil || got != v || !got.Matches(p) {
			t.Fatalf("chunk round trip at offset %d: %v", p.Offset, err)
		}
		p.Offset++
		if got.Matches(p) {
			t.Fatal("accepted an unexpected byte position")
		}
	}
	for _, raw := range []string{
		`{"text":"","next_offset":1,"eof":false}`, `{"text":"界","next_offset":2,"eof":true}`,
		`{"text":"x","next_offset":1048577,"eof":true}`, `{"text":"x","next_offset":1048576,"eof":false}`,
		`{"text":"x","next_offset":"1","eof":true}`, `{"text":"x","next_offset":1}`,
		`{"text":"\ud800","next_offset":3,"eof":true}`, `{"text":"x","next_offset":1,"eof":true,"sha256":"private"}`,
		`{"text":"` + strings.Repeat("x", 65537) + `","next_offset":65537,"eof":true}`,
	} {
		o, err := parseObject([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeHistoryInputReadResult(o); err == nil {
			t.Fatalf("accepted invalid chunk of %d encoded bytes", len(raw))
		}
	}
}

func TestHistoryInputProjectionCodec(t *testing.T) {
	for _, v := range []HistoryInput{
		{Kind: "user", State: "withheld"}, {Kind: "delegation", State: "unrecorded"},
		{Kind: "user", State: "recorded", Bytes: 8192, Text: strings.Repeat("界", 2730) + "<&"},
		{Kind: "user", State: "recorded", Bytes: 8193}, {Kind: "delegation", State: "truncated", Bytes: 1 << 20},
	} {
		raw, err := json.Marshal(v)
		var got HistoryInput
		if err != nil || json.Unmarshal(raw, &got) != nil || got != v {
			t.Fatalf("input round trip failed for %s/%s, %d bytes", v.Kind, v.State, v.Bytes)
		}
	}
	for _, raw := range []string{
		`{"kind":"rules","state":"unrecorded"}`, `{"kind":"user","state":"truncated","bytes":1048576}`,
		`{"kind":"user","state":"withheld","text":""}`, `{"kind":"user","state":"unrecorded","bytes":0}`,
		`{"kind":"user","state":"withheld","text":"x","bytes":1}`, `{"kind":"user","state":"unrecorded","ref":{}}`,
		`{"kind":"user","state":"recorded","text":"界","bytes":1}`, `{"kind":"user","state":"recorded","bytes":8192}`,
		`{"kind":"user","state":"recorded","bytes":8193,"text":"x"}`, `{"kind":"user","state":"recorded","bytes":1048577}`,
		`{"kind":"user","state":"recorded","bytes":3,"text":"\ud800"}`, `{"kind":"user","state":"recorded","bytes":"8193"}`,
	} {
		var got HistoryInput
		if json.Unmarshal([]byte(raw), &got) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
