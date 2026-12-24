package diagnostics

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	hostID = "0123456789abcdef0123456789abcdef"
	sample = `{"seq":"1","at":"2026-01-02T03:04:05Z","level":"info","component":"core","operation":"start","result":"ok"}`
)

func stamped(t *testing.T, op Operation, result Result, f Fields) Entry {
	t.Helper()
	record, err := NewRecord(Info, op, result, f)
	if err != nil {
		t.Fatal(err)
	}
	e, err := record.Entry(1, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRuntimeReasonLogScope(t *testing.T) {
	f := providerapi.OfficialFailure("codex", "protocol_invalid")
	f.RuntimeReason = "tool_input"
	fields := Fields{Failure: f, RunID: hostID, Attrs: Attrs{Driver: "codex"}}
	e := stamped(t, TurnFinish, Failed, fields)
	line, err := e.Line()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeLine(line)
	if err != nil || got.Failure == nil || *got.Failure != *f {
		t.Fatal("lost runtime reason in log", err)
	}
	for _, tc := range []struct {
		op     Operation
		result Result
	}{{TurnStart, Failed}, {TurnFinish, Cancelled}, {TurnFinish, DeadlineExceeded}, {OfficialModelsDiscover, Failed}, {ModelRoute, Failed}} {
		if _, err := NewRecord(Error, tc.op, tc.result, fields); err == nil {
			t.Fatal("accepted runtime reason outside failed turn", tc)
		}
	}
	fields.Attrs.Driver = "claude"
	if _, err := NewRecord(Error, TurnFinish, Failed, fields); err == nil {
		t.Fatal("accepted a different driver for this interaction")
	}
	f.RuntimeReason, f.Check = "", "model_list"
	if _, err := NewRecord(Error, TurnFinish, Failed, Fields{Failure: f}); err == nil {
		t.Fatal("model discovery check on a turn")
	}
	stamped(t, OfficialModelsDiscover, Failed, Fields{Failure: f})
}

func TestOperationResults(t *testing.T) {
	for _, tc := range []struct {
		op     Operation
		pair   string
		result Result
	}{
		{CoreStart, "core/start", OK},
		{CoreStop, "core/stop", DeadlineExceeded},
		{WorkspaceOpen, "core/workspace_open", Failed},
		{SnapshotLoad, "core/snapshot_load", OK},
		{ModelRoute, "core/model_route", Failed},
		{TurnStart, "core/turn_start", OK},
		{TurnFinish, "core/turn_finish", Cancelled},
		{TreeCommit, "core/tree_commit", OK},
		{InteractionRequest, "core/interaction_request", OK},
		{InteractionAnswer, "core/interaction_answer", OK},
		{WorktreeGit, "worktree/git", Failed},
		{Reclaim, "proctree/reclaim", ReclaimIncomplete},
		{CatalogInit, "modelcatalog/init", CacheInvalid},
		{ModelMetadataRefresh, "modelcatalog/model_metadata_refresh", CatalogTooSmall},
		{ModelMetadataRefresh, "modelcatalog/model_metadata_refresh", CacheWriteFailed},
		{Scan, "injectscan/scan", MarkerDetected},
		{Scan, "injectscan/scan", TextRejected},
		{ConfigCatalog, "config/config_catalog", "config_conflict"},
		{ConfigGet, "config/config_get", "config_io_error"},
		{ConfigApply, "config/config_apply", "config_in_use"},
		{ConfigInit, "config/config_init", "config_exists"},
		{CredentialSet, "config/credential_set", "credential_invalid"},
		{CredentialDelete, "config/credential_delete", "credential_in_use"},
		{ProviderProbe, "inspection/provider_probe", "credential_unavailable"},
		{ProviderProbe, "inspection/provider_probe", "auth_required"},
		{ProviderModelsDiscover, "inspection/provider_models_discover", "response_invalid"},
		{OfficialCLICheck, "inspection/official_cli_check", "inspection_busy"},
		{OfficialCLICheck, "inspection/official_cli_check", "executable_unsafe"},
	} {
		e := stamped(t, tc.op, tc.result, Fields{})
		if e.Component+"/"+string(e.Operation) != tc.pair || e.Result != tc.result {
			t.Fatalf("%s: unexpected entry %+v", tc.pair, e)
		}
		line, err := e.Line()
		if err != nil || len(line) > MaxLineBytes {
			t.Fatalf("%s: line = %q, %v", tc.pair, line, err)
		}
		got, err := DecodeLine(line)
		if err != nil || got != e {
			t.Fatalf("%s: decoded %+v, %v", tc.pair, got, err)
		}
		wire, err := json.Marshal(got)
		if err != nil || string(wire)+"\n" != string(line) {
			t.Fatalf("%s: wire = %q, %v", tc.pair, wire, err)
		}
	}
}

func TestQuotaDiagnosticsCorrelationCodec(t *testing.T) {
	for _, result := range []Result{OK, Failed, Cancelled, DeadlineExceeded, UnknownProvider, "core_closing", "inspection_busy",
		"config_conflict", "config_invalid", "config_unsafe", "config_io_error", "unsupported", "response_invalid",
		"response_too_large", "auth_required", "forbidden", "remote_unavailable"} {
		e := stamped(t, OfficialQuotaRead, result, Fields{CorrelationID: hostID, DurationMS: new(int64(0))})
		line, err := e.Line()
		if err != nil || e.Result != result || !bytes.Contains(line, []byte(`"correlation_id":"`+hostID+`"`)) {
			t.Fatalf("invalid quota entry for %s: %q, %v", result, line, err)
		}
		if got, err := DecodeLine(line); err != nil || !reflect.DeepEqual(got, e) {
			t.Fatalf("failed to round trip %s: %v", result, err)
		}
	}
	for _, op := range []Operation{CoreStart, ConfigApply, ModelMetadataRefresh} {
		if _, err := NewRecord(Info, op, OK, Fields{CorrelationID: hostID}); err == nil {
			t.Fatalf("accepted correlation on %s", op)
		}
	}
	const prefix = `{"seq":"1","at":"2026-01-02T03:04:05Z","level":"warn","component":"inspection","operation":"official_quota_read","result":"inspection_busy"`
	const field = `,"correlation_id":"` + hostID + `"`
	for _, row := range []string{
		prefix + `,"correlation_id":null`, prefix + `,"correlation_id":""`, prefix + `,"correlation_id":123`,
		prefix + `,"correlation_id":"private"`, prefix + strings.ToUpper(field), prefix + field + field,
		prefix + strings.Replace(field, hostID, strings.ToUpper(hostID), 1),
		prefix + strings.Replace(field, hostID, hostID[1:], 1), prefix + strings.Replace(field, hostID, hostID+"a", 1),
		prefix + `,"request_id":"private"`, prefix + `,"duration_ms":-1`, strings.TrimSuffix(sample, "}") + field,
		strings.Replace(prefix, "inspection_busy", "cache_write_failed", 1),
		strings.Replace(prefix, "inspection_busy", "command_failed", 1),
		strings.Replace(prefix, "official_quota_read", "official_account_read", 1),
	} {
		if _, err := DecodeLine([]byte(row + "}\n")); err == nil {
			t.Fatalf("accepted invalid inspection row %s", row)
		}
	}
	exact := prefix + field + strings.Repeat(" ", MaxLineBytes-len(prefix)-len(field)-2) + "}\n"
	if _, err := DecodeLine([]byte(exact)); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeLine([]byte(" " + exact)); err == nil {
		t.Fatal("accepted oversized quota entry")
	}
}

func TestProviderRedactionAndUnknownFailures(t *testing.T) {
	hash, other := NewProviderHasher(), NewProviderHasher()
	const name = "SECRET_PROVIDER 供应商"
	id := hash(name)
	if id != hash(name) || id == hash(name+"2") || id == other(name) ||
		!regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id.String()) || hash(hostID).String() == hostID {
		t.Fatal("unexpected provider pseudonym")
	}
	unknown := stamped(t, CoreStart, OK, Fields{ProviderID: hash("")})
	if line, err := unknown.Line(); err != nil || string(line) != sample+"\n" {
		t.Fatalf("unexpected optional fields %q, %v", line, err)
	}
	missing := stamped(t, ProviderProbe, UnknownProvider, Fields{ProviderID: id})
	line, err := missing.Line()
	if err != nil || missing.Result != UnknownProvider || bytes.Contains(line, []byte("provider_id")) {
		t.Fatalf("unknown provider retained an ID: %q, %v", line, err)
	}
	forged := strings.Replace(string(line), "}", `,"provider_id":"`+id.String()+`"}`, 1)
	if _, err := DecodeLine([]byte(forged)); err == nil {
		t.Fatal("accepted unknown provider with ID")
	}
	for _, marker := range []string{"SECRET_KEY", "Bearer SECRET_HEADER", "SECRET_RULES", "SECRET_ANSWER", "SECRET_TOOL",
		"SECRET_MEDIA", "https://SECRET_HTTP.invalid/", "git: SECRET_GIT", "stderr: SECRET_PROCESS"} {
		e := stamped(t, ProviderProbe, Result(marker), Fields{ProviderID: id})
		line, err := e.Line()
		if err != nil || e.Result != Failed || bytes.Contains(line, []byte("SECRET")) || !bytes.Contains(line, []byte(id.String())) {
			t.Fatalf("redaction failed for %q: %q, %v", marker, line, err)
		}
		got, err := DecodeLine(line)
		if err != nil || got != e {
			t.Fatalf("digest did not round trip: %+v, %v", got, err)
		}
	}
}

func TestMeasurementsAndWriterStamp(t *testing.T) {
	for i, driver := range []string{"native", "codex", "claude", "acp"} {
		fields := Fields{
			DurationMS: new(int64(0)), TreeID: hostID, RunID: hostID, TaskID: hostID, InstanceID: hostID,
			Attrs: Attrs{Count: new(int64(0)), HTTPStatus: new([]int{100, 200, 429, 599}[i]), Driver: driver,
				ReclaimScope: []string{"tree", "root_only", "unconfirmed", ""}[i]},
		}
		r, err := NewRecord([]Level{Debug, Info, Warn, Error}[i], TurnFinish, OK, fields)
		if err != nil {
			t.Fatal(err)
		}
		*fields.DurationMS, *fields.Attrs.Count, *fields.Attrs.HTTPStatus = -1, -1, 600
		at := time.Date(2026, 1, 2, 11, 4, 5, 1, time.FixedZone("local", 8*3600))
		e, err := r.Entry(math.MaxInt64, at)
		if err != nil || e.At != "2026-01-02T03:04:05.000000001Z" {
			t.Fatalf("unexpected stamp %+v, %v", e, err)
		}
		wire, err := json.Marshal(e)
		if err != nil || !bytes.Contains(wire, []byte(`"duration_ms":0`)) || !bytes.Contains(wire, []byte(`"count":0`)) {
			t.Fatalf("measurements = %q, %v", wire, err)
		}
		var got Entry
		if err := json.Unmarshal(wire, &got); err != nil || !reflect.DeepEqual(e, got) {
			t.Fatalf("decoded %+v, %v", got, err)
		}
		*e.Attrs.Count = -1
		if _, err := e.Line(); err == nil {
			t.Fatal("invalid entry serialized")
		}
		again, err := r.Entry(math.MaxInt64, at)
		if err != nil || !reflect.DeepEqual(again, got) {
			t.Fatal("entry mutated the original record")
		}
	}
}

func TestProducerValidation(t *testing.T) {
	for _, tc := range []struct {
		level  Level
		op     Operation
		fields Fields
	}{
		{"SECRET", CoreStart, Fields{}}, {Info, "SECRET", Fields{}},
		{Info, CoreStart, Fields{TreeID: "SECRET"}}, {Info, CoreStart, Fields{RunID: strings.ToUpper(hostID)}},
		{Info, CoreStart, Fields{TaskID: hostID[1:]}}, {Info, CoreStart, Fields{InstanceID: hostID + "0"}},
		{Info, CoreStart, Fields{DurationMS: new(int64(-1))}}, {Info, CoreStart, Fields{Attrs: Attrs{Count: new(int64(-1))}}},
		{Info, CoreStart, Fields{Attrs: Attrs{HTTPStatus: new(99)}}}, {Info, CoreStart, Fields{Attrs: Attrs{HTTPStatus: new(600)}}},
		{Info, CoreStart, Fields{Attrs: Attrs{Driver: "SECRET"}}}, {Info, CoreStart, Fields{Attrs: Attrs{ReclaimScope: "SECRET"}}},
	} {
		if _, err := NewRecord(tc.level, tc.op, OK, tc.fields); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("invalid producer input %+v: %v", tc, err)
		}
	}
	for op, result := range map[Operation]Result{
		TurnStart: MarkerDetected, Scan: CacheInvalid, WorktreeGit: ReclaimIncomplete, CatalogInit: CacheWriteFailed,
		ConfigGet: "config_exists", CredentialSet: "config_in_use", ProviderProbe: "credential_in_use",
		OfficialCLICheck: "auth_required", ProviderModelsDiscover: "executable_missing", ModelMetadataRefresh: "unknown_provider",
	} {
		e := stamped(t, op, result, Fields{})
		if e.Result != Failed {
			t.Fatalf("%s accepted %s", op, result)
		}
		e.Result = result
		if _, err := json.Marshal(e); err == nil {
			t.Fatalf("serialized mismatched result %s/%s", op, result)
		}
	}
}

func TestSequences(t *testing.T) {
	for seq, want := range map[Sequence]string{0: `"0"`, 1: `"1"`, math.MaxInt64: `"9223372036854775807"`} {
		raw, err := json.Marshal(seq)
		var got Sequence
		if err != nil || string(raw) != want || json.Unmarshal(raw, &got) != nil || got != seq {
			t.Fatalf("sequence %d encoded %q and decoded %d, %v", seq, raw, got, err)
		}
	}
	for _, raw := range []string{`""`, `"00"`, `"01"`, `"-1"`, `"-0"`, `"+1"`, `" 1"`, `"1.0"`, `"1e3"`,
		`"9223372036854775808"`, `1`, `null`, `true`} {
		var got Sequence
		if json.Unmarshal([]byte(raw), &got) == nil {
			t.Fatalf("accepted sequence %s", raw)
		}
	}
	if _, err := json.Marshal(Sequence(-1)); err == nil {
		t.Fatal("serialized negative sequence")
	}
	r, err := NewRecord(Info, CoreStart, OK, Fields{})
	if err != nil {
		t.Fatal(err)
	}
	for _, seq := range []int64{-1, 0} {
		if _, err := r.Entry(seq, time.Now()); err == nil {
			t.Fatalf("stamped entry %d", seq)
		}
	}
}

func TestStrictEntryDecode(t *testing.T) {
	bad := []string{"null", "[]", "{}", sample + sample, sample[:len(sample)-1]}
	for _, pair := range [][2]string{
		{`"seq":"1"`, `"seq":"0"`}, {`"seq":"1"`, `"seq":1`}, {`"seq":"1"`, `"seq":"01"`},
		{`"seq":"1",`, ""}, {`"at"`, `"AT"`}, {"01-02", "02-30"}, {"05Z", "05+00:00"}, {"05Z", "05.1234567890Z"},
		{"info", "trace"}, {"core", "inspection"}, {"start", "reclaim"}, {"start", "SECRET"}, {"ok", "SECRET"},
		{"ok", "marker_detected"}, {`"result":"ok"`, `"result":null`},
	} {
		bad = append(bad, strings.Replace(sample, pair[0], pair[1], 1))
	}
	for _, field := range []string{
		`"seq":"1"`, `"\u0073eq":"1"`, `"extra":"SECRET"`, `"duration_ms":null`, `"duration_ms":-1`, `"duration_ms":1.2`,
		`"tree_id":""`, `"run_id":"SECRET"`, `"task_id":null`, `"provider_id":"SECRET"`, `"instance_id":"SECRET"`,
		`"attrs":null`, `"attrs":[]`, `"attrs":{"secret":"SECRET"}`, `"attrs":{"count":1,"count":1}`, `"attrs":{"Count":2}`,
		`"attrs":{"count":null}`, `"attrs":{"count":-1}`, `"attrs":{"count":"1"}`, `"attrs":{"http_status":0}`,
		`"attrs":{"http_status":99}`, `"attrs":{"http_status":600}`, `"attrs":{"driver":"SECRET"}`, `"attrs":{"reclaim_scope":""}`,
		`"attrs":{"reclaim_scope":"SECRET"}`,
	} {
		bad = append(bad, sample[:len(sample)-1]+","+field+"}")
	}
	for _, raw := range bad {
		var e Entry
		if err := json.Unmarshal([]byte(raw), &e); err == nil || strings.Contains(err.Error(), "SECRET") || e != (Entry{}) {
			t.Fatalf("wire accepted or echoed %s: %+v, %v", raw, e, err)
		}
		if got, err := DecodeLine([]byte(raw + "\n")); err == nil || strings.Contains(err.Error(), "SECRET") || got != (Entry{}) {
			t.Fatalf("line accepted or echoed %s: %+v, %v", raw, got, err)
		}
	}
}

func TestLineBoundary(t *testing.T) {
	padded := "{" + strings.Repeat(" ", MaxLineBytes-len(sample)-1) + sample[1:]
	e, err := DecodeLine([]byte(padded + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := json.Marshal(e); err != nil || string(raw) != sample {
		t.Fatalf("expected re-encoded fields, got %q, %v", raw, err)
	}
	for _, line := range []string{"", "\n", sample, sample + "\n\n", "{\n" + sample[1:] + "\n", padded + " \n", sample + "\xff\n"} {
		if _, err := DecodeLine([]byte(line)); err == nil {
			t.Fatalf("accepted bad line (%d bytes)", len(line))
		}
	}
	if json.Unmarshal([]byte("{ "+padded[1:]), &e) == nil {
		t.Fatal("oversize entry accepted on the wire")
	}
}
