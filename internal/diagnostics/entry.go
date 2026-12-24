// Package diagnostics defines the bounded, redacted records shared by Core
// diagnostics storage and clients.
package diagnostics

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type Level string

const (
	Debug Level = "debug"
	Info  Level = "info"
	Warn  Level = "warn"
	Error Level = "error"
)

func (l Level) Valid() bool {
	return l == Debug || l == Info || l == Warn || l == Error
}

type Operation string

const (
	CoreStart              Operation = "start"
	CoreStop               Operation = "stop"
	WorkspaceOpen          Operation = "workspace_open"
	SnapshotLoad           Operation = "snapshot_load"
	ModelRoute             Operation = "model_route"
	TurnStart              Operation = "turn_start"
	TurnFinish             Operation = "turn_finish"
	TreeCommit             Operation = "tree_commit"
	InteractionRequest     Operation = "interaction_request"
	InteractionAnswer      Operation = "interaction_answer"
	WorktreeGit            Operation = "git"
	Reclaim                Operation = "reclaim"
	CatalogInit            Operation = "init"
	ModelMetadataRefresh   Operation = "model_metadata_refresh"
	Scan                   Operation = "scan"
	ConfigCatalog          Operation = "config_catalog"
	ConfigGet              Operation = "config_get"
	ConfigApply            Operation = "config_apply"
	ConfigInit             Operation = "config_init"
	CredentialSet          Operation = "credential_set"
	CredentialDelete       Operation = "credential_delete"
	ProviderProbe          Operation = "provider_probe"
	ProviderModelsDiscover Operation = "provider_models_discover"
	PresetModelsDiscover   Operation = "preset_models_discover"
	OfficialCLICheck       Operation = "official_cli_check"
	OfficialSetupCheck     Operation = "official_setup_check"
	OfficialModelsDiscover Operation = "official_models_discover"
	OfficialQuotaRead      Operation = "official_quota_read"
)

// Component is derived from the operation and is empty for unknown operations.
func (op Operation) Component() string {
	switch op {
	case CoreStart, CoreStop, WorkspaceOpen, SnapshotLoad, ModelRoute, TurnStart, TurnFinish, TreeCommit, InteractionRequest, InteractionAnswer:
		return "core"
	case WorktreeGit:
		return "worktree"
	case Reclaim:
		return "proctree"
	case CatalogInit, ModelMetadataRefresh:
		return "modelcatalog"
	case Scan:
		return "injectscan"
	case ConfigCatalog, ConfigGet, ConfigApply, ConfigInit, CredentialSet, CredentialDelete:
		return "config"
	case ProviderProbe, ProviderModelsDiscover, PresetModelsDiscover, OfficialCLICheck, OfficialSetupCheck, OfficialModelsDiscover, OfficialQuotaRead:
		return "inspection"
	}
	return ""
}

type Result string

const (
	OK                Result = "ok"
	Failed            Result = "failed"
	Cancelled         Result = "cancelled"
	DeadlineExceeded  Result = "deadline_exceeded"
	MarkerDetected    Result = "marker_detected"
	TextRejected      Result = "text_rejected"
	CacheInvalid      Result = "cache_invalid"
	CatalogTooSmall   Result = "catalog_too_small"
	CacheWriteFailed  Result = "cache_write_failed"
	ReclaimIncomplete Result = "reclaim_incomplete"
	UnknownProvider   Result = "unknown_provider"
)

// Only command and observation codes are accepted. Capability gates and
// individual catalog item permissions are not operation outcomes.
func (op Operation) allows(result Result) bool {
	if op == OfficialModelsDiscover || op == OfficialQuotaRead {
		switch result {
		case OK, Failed, Cancelled, DeadlineExceeded, UnknownProvider, "core_closing", "inspection_busy",
			"config_conflict", "config_invalid", "config_unsafe", "config_io_error", "unsupported",
			"response_invalid", "response_too_large":
			return true
		case "auth_required", "forbidden", "remote_unavailable":
			return op == OfficialQuotaRead
		}
		return false
	}
	if op == OfficialSetupCheck {
		switch result {
		case OK, Failed, Cancelled, DeadlineExceeded, "core_closing", "inspection_busy",
			"unsupported", "executable_missing", "executable_unsafe", "executable_unknown":
			return true
		}
		return false
	}
	switch result {
	case OK, Failed, Cancelled, DeadlineExceeded:
		return true
	case MarkerDetected, TextRejected:
		return op == Scan
	case ReclaimIncomplete:
		return op == Reclaim
	case CacheInvalid:
		return op == CatalogInit
	case CatalogTooSmall:
		return op == CatalogInit || op == ModelMetadataRefresh
	case CacheWriteFailed:
		return op == ModelMetadataRefresh
	case "config_invalid", "config_unsafe", "config_io_error":
		return op.Component() == "config" || op.Component() == "inspection"
	case "config_conflict":
		return op.Component() == "config" && op != ConfigGet || op.Component() == "inspection"
	case "receipt_too_large":
		return op == ConfigCatalog
	case "config_exists":
		return op == ConfigInit
	case "config_in_use":
		return op == ConfigApply
	case "credential_invalid", "credential_in_use":
		return op == CredentialSet || op == CredentialDelete
	case "core_closing":
		return op == ConfigInit || op == ConfigApply || op == CredentialSet || op == CredentialDelete ||
			op.Component() == "inspection" || op == ModelMetadataRefresh
	case "inspection_busy", "remote_unavailable", "redirect_blocked", "response_invalid", "response_too_large":
		return op.Component() == "inspection" || op == ModelMetadataRefresh
	case UnknownProvider, "credential_unavailable", "unsupported", "rate_limited", "forbidden":
		return op.Component() == "inspection"
	case "auth_required":
		return op == ProviderProbe || op == ProviderModelsDiscover || op == PresetModelsDiscover
	case "invalid_workspace":
		return op == ProviderProbe // ACP inspection
	case "unsupported_profile", "unsupported_driver", "executable_missing", "executable_unsafe", "executable_unknown":
		return op == ProviderProbe || op == OfficialCLICheck
	}
	return false
}

// ProviderID has no public constructor from a string, even for names that
// happen to look like a digest.
type ProviderID struct{ digest string }

func (id ProviderID) String() string { return id.digest }

// NewProviderHasher creates one independent key per Core lifetime. Pass only
// resolved instance IDs. An empty ID means the instance is unknown.
func NewProviderHasher() func(string) ProviderID {
	var key [sha256.Size]byte
	rand.Read(key[:])
	return func(resolvedID string) ProviderID {
		if resolvedID == "" {
			return ProviderID{}
		}
		mac := hmac.New(sha256.New, key[:])
		mac.Write([]byte(resolvedID))
		return ProviderID{hex.EncodeToString(mac.Sum(nil)[:16])}
	}
}

// Fields contains only host-confirmed identifiers and scalar measurements.
// A nil measurement is absent, while a measured zero is preserved.
type Fields struct {
	Failure       *providerapi.Failure `json:"failure,omitempty"`
	DurationMS    *int64               `json:"duration_ms,omitempty"`
	TreeID        string               `json:"tree_id,omitempty"`
	RunID         string               `json:"run_id,omitempty"`
	TaskID        string               `json:"task_id,omitempty"`
	ProviderID    ProviderID           `json:"provider_id,omitzero"`
	InstanceID    string               `json:"instance_id,omitempty"`
	CorrelationID string               `json:"correlation_id,omitempty"`
	Attrs         Attrs                `json:"attrs,omitzero"`
}

type Attrs struct {
	Count        *int64 `json:"count,omitempty"`
	HTTPStatus   *int   `json:"http_status,omitempty"`
	Driver       string `json:"driver,omitempty"`
	ReclaimScope string `json:"reclaim_scope,omitempty"`
}

func (f Fields) clone() Fields {
	if f.Failure != nil {
		v := *f.Failure
		if v.RPCCode != nil {
			v.RPCCode = new(*v.RPCCode)
		}
		if v.ExitCode != nil {
			v.ExitCode = new(*v.ExitCode)
		}
		f.Failure = &v
	}
	if f.DurationMS != nil {
		f.DurationMS = new(*f.DurationMS)
	}
	if f.Attrs.Count != nil {
		f.Attrs.Count = new(*f.Attrs.Count)
	}
	if f.Attrs.HTTPStatus != nil {
		f.Attrs.HTTPStatus = new(*f.Attrs.HTTPStatus)
	}
	return f
}

var (
	errEntry    = errors.New("diagnostics: invalid entry")
	idPattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	timePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?Z$`)
)

func (f Fields) valid() bool {
	for _, id := range [...]string{f.TreeID, f.RunID, f.TaskID, f.ProviderID.digest, f.InstanceID, f.CorrelationID} {
		if id != "" && !idPattern.MatchString(id) {
			return false
		}
	}
	return (f.DurationMS == nil || *f.DurationMS >= 0) && f.Attrs.valid()
}

func (a Attrs) valid() bool {
	switch a.Driver {
	case "", "native", "codex", "claude", "acp", "antigravity":
	default:
		return false
	}
	switch a.ReclaimScope {
	case "", "tree", "root_only", "unconfirmed":
	default:
		return false
	}
	return (a.Count == nil || *a.Count >= 0) &&
		(a.HTTPStatus == nil || *a.HTTPStatus >= 100 && *a.HTTPStatus <= 599)
}

// Record is the immutable input to the single writer. It never retains
// caller-owned pointers or an unrecognized result.
type Record struct{ body body }

type body struct {
	Level     Level     `json:"level"`
	Component string    `json:"component"`
	Operation Operation `json:"operation"`
	Result    Result    `json:"result"`
	Fields
}

func NewRecord(level Level, op Operation, result Result, fields Fields) (Record, error) {
	if result == UnknownProvider {
		fields.ProviderID = ProviderID{}
	}
	if !op.allows(result) {
		result = Failed
	}
	b := body{level, op.Component(), op, result, fields.clone()}
	if !b.valid() {
		return Record{}, errEntry
	}
	return Record{b}, nil
}

func (b body) valid() bool {
	if b.Failure != nil && b.Failure.Check != "" && (b.Operation != OfficialModelsDiscover || b.Result == DeadlineExceeded || b.Result == "core_closing") {
		return false
	}
	if f := b.Failure; f != nil && f.RuntimeReason != "" && (b.Operation != TurnFinish || b.Result != Failed ||
		f.RuntimeReason == "workflow_supervision" && b.TaskID != "" ||
		b.Attrs.Driver != "" && f.Source != "core" && f.Source != b.Attrs.Driver) {
		return false
	}
	return (b.Failure == nil || b.Failure.Valid() && b.Result != OK && b.Result != Cancelled) && b.Level.Valid() && b.Component != "" && b.Component == b.Operation.Component() &&
		(b.CorrelationID == "" || b.Component == "inspection") &&
		b.Operation.allows(b.Result) && (b.Result != UnknownProvider || b.ProviderID.digest == "") && b.Fields.valid()
}

// Entry is the shared JSON representation for history and live delivery.
type Entry struct {
	Seq Sequence `json:"seq"`
	At  string   `json:"at"`
	body
}

// Entry stamps a candidate for the writer. Publication follows acceptance by
// the backing store.
func (r Record) Entry(seq int64, at time.Time) (Entry, error) {
	at = at.UTC()
	if seq < 1 || r.body.Component == "" || at.Year() < 0 || at.Year() > 9999 {
		return Entry{}, errEntry
	}
	e := Entry{Sequence(seq), at.Format(time.RFC3339Nano), r.body}
	e.Fields = e.Fields.clone()
	return e, nil
}

func (e Entry) valid() bool {
	if e.Seq < 1 || !timePattern.MatchString(e.At) || !e.body.valid() {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, e.At)
	return err == nil
}
