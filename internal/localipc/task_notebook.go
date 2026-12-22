package localipc

import (
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

var errTaskNotebook = errors.New("localipc: invalid task notebook")

const maxNotebookOffset = 1<<53 - 1 // Numeric offsets must round-trip in the desktop client.

func (p ReadTaskNotebookParams) valid() bool {
	switch p.Section {
	case "overview", "requirements", "progress", "notes", "plan", "data":
		return strings.TrimSpace(p.Workspace) != "" && hexIDPattern.MatchString(p.TreeID) && p.HeadSeq > 0 &&
			p.Offset >= 0 && int64(p.Offset) <= maxNotebookOffset
	}
	return false
}

func decodeReadTaskNotebook(o object) (ReadTaskNotebookParams, error) {
	var p ReadTaskNotebookParams
	if o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "head_seq": (*wireSequence)(&p.HeadSeq),
		"section": &p.Section, "offset": &p.Offset,
	}, nil) != nil || !p.valid() {
		return ReadTaskNotebookParams{}, errTaskNotebook
	}
	return p, nil
}

func (c *Client) ReadTaskNotebook(id string, p ReadTaskNotebookParams) error {
	return c.Send(id, ReadTaskNotebook, p)
}

func (p TaskNotebookPage) request() ReadTaskNotebookParams {
	return ReadTaskNotebookParams{Workspace: p.Workspace, TreeID: p.TreeID, HeadSeq: p.HeadSeq, Section: p.Section, Offset: p.Offset}
}

func (v ReadTaskNotebookResult) Matches(p ReadTaskNotebookParams) bool {
	p.AllowWorkflows = false // A connection grant is never part of the wire request.
	return v.TaskNotebook.request() == p
}

func (p TaskNotebookPage) needsWorkflows() bool {
	for _, item := range p.Items {
		switch item.Kind {
		case "node", "report", "supplement", "acceptance", "followup", "decision_request":
			return true
		}
	}
	return false
}

// Bind all five fields without retaining workspace paths in privateRequests.
type notebookReply requestSignature

func (w notebookReply) matches(value any) bool {
	v, ok := value.(ReadTaskNotebookResult)
	return ok && requestSignature(w) == signature(Request{Method: ReadTaskNotebook, Params: v.TaskNotebook.request()})
}

func (p *TaskNotebookPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var page TaskNotebookPage
	if err != nil || o.decode(map[string]any{
		"workspace": (*unicodeText)(&page.Workspace), "tree_id": &page.TreeID, "head_seq": (*wireSequence)(&page.HeadSeq),
		"section": &page.Section, "offset": &page.Offset, "version": (*wireSequence)(&page.Version), "items": &page.Items,
	}, map[string]any{"next_offset": &page.NextOffset}) != nil || o["next_offset"] != nil && page.NextOffset == 0 {
		return errTaskNotebook
	}
	if err := page.validate(); err != nil {
		return err
	}
	*p = page
	return nil
}

func (i *TaskNotebookItem) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"seq": (*wireSequence)(&i.Seq), "kind": &i.Kind, "author": &i.Author,
		"text": (*unicodeText)(&i.Text), "version": (*wireSequence)(&i.Version),
	}, nil) != nil {
		return errTaskNotebook
	}
	return nil
}

func (i TaskNotebookItem) belongs(section string) bool {
	switch i.Kind {
	case "input", "steer", "supplement":
		return i.Author == "user" && (section == "requirements" || section == "overview")
	case "decision":
		return i.Author == "user" && (section == "requirements" || section == "progress" || section == "overview")
	case "run", "tool", "child", "node", "acceptance":
		return i.Author == "core" && (section == "progress" || section == "overview")
	case "report", "followup", "decision_request":
		return i.Author == "model" && (section == "progress" || section == "overview")
	case "notes", "plan", "data":
		return i.Author == "model" && (section == i.Kind || section == "overview")
	}
	return false
}

func (p TaskNotebookPage) validate() error {
	writable := p.Section == "notes" || p.Section == "plan" || p.Section == "data"
	if !p.request().valid() || checkFrameStrings(p.Workspace) != nil || p.Items == nil ||
		p.Version < 0 || p.Version > p.HeadSeq || !writable && p.Version != p.HeadSeq ||
		p.NextOffset != 0 && (p.NextOffset <= p.Offset || int64(p.NextOffset) > maxNotebookOffset || p.NextOffset-p.Offset != len(p.Items)) {
		return errTaskNotebook
	}
	left := driver.MaxNotebookResultBytes
	for _, i := range p.Items {
		left -= len(i.Text)
		if !i.belongs(p.Section) || i.Seq <= 0 || i.Seq > p.HeadSeq || i.Version <= 0 || i.Version > p.HeadSeq ||
			writable && i.Version != p.Version || i.Text == "" || left < 0 || checkFrameStrings(i.Text) != nil {
			return errTaskNotebook
		}
	}
	return nil
}
