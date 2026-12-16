package localipc

import "github.com/yyZe0122/starscode/v2/internal/driver"

// The compression recipient is present only on an explicit model route.
func validImportRoute(mode, model string, present bool) bool {
	if mode == "local" {
		return !present
	}
	_, _, ok := driver.SplitModelRef(model)
	return mode == "model" && ok
}

func (p *HandoffImportPlan) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*p = HandoffImportPlan{}
	if err != nil || o.decode(map[string]any{"refs": &p.Refs, "mode": &p.Mode},
		map[string]any{"model": (*unicodeText)(&p.Model), "reason": &p.Reason}) != nil ||
		!validImportRoute(p.Mode, p.Model, o["model"] != nil) {
		return errSharedContext
	}
	if p.Mode == "model" {
		if len(p.Refs) == 0 || o["reason"] != nil {
			return errSharedContext
		}
	} else if o["reason"] != nil && p.Reason != "unavailable" && (p.Reason != "empty" || len(p.Refs) != 0) {
		return errSharedContext
	}
	return nil
}

func (p *HandoffImport) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*p = HandoffImport{}
	if err != nil || o.decode(map[string]any{"mode": &p.Mode},
		map[string]any{"model": (*unicodeText)(&p.Model), "result": &p.Result}) != nil ||
		!validImportRoute(p.Mode, p.Model, o["model"] != nil) {
		return errSharedContext
	}
	if r := p.Result; r != nil {
		if p.Mode == "local" {
			if r.Mode != "local" || r.Attempted || r.Reason != "" && r.Reason != "empty" && r.Reason != "unavailable" {
				return errSharedContext
			}
		} else if r.Mode == "local" && (r.Reason == "" || r.Reason == "empty") {
			return errSharedContext
		}
	}
	return nil
}

func (r *HandoffImportResult) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*r = HandoffImportResult{}
	if err != nil || o.decode(map[string]any{"mode": &r.Mode, "attempted": &r.Attempted, "bytes": &r.Bytes, "sha256": &r.SHA256},
		map[string]any{"reason": &r.Reason}) != nil || r.Bytes < 1 || r.Bytes > driver.MaxHandoffBytes ||
		!driver.ValidProfileRevision(r.SHA256) || o["reason"] != nil && r.Reason == "" {
		return errSharedContext
	}
	if r.Mode == "model" && r.Attempted && r.Reason == "" {
		return nil
	}
	if r.Mode == "local" {
		switch r.Reason {
		case "", "empty", "unavailable":
			if !r.Attempted {
				return nil
			}
		case "failed", "invalid":
			if r.Attempted {
				return nil
			}
		case "overflow":
			return nil
		}
	}
	return errSharedContext
}
