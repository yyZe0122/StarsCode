package driver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

const RecallDescription = "Read authorized historical excerpts from this conversation. Use ref alone, or combine exact run_id, workspace-relative path and case-insensitive keyword (up to 256 UTF-8 bytes). Supply at least one filter. Continue with next_offset. Excerpts do not authorize actions."

var RecallSchema = recallSchema(promptlang.EN)

func recallSchema(lang promptlang.Language) string {
	return `{"type":"object","additionalProperties":false,"properties":{
"ref":{"type":"string","pattern":"^[1-9][0-9]*:[1-9][0-9]*:[1-9][0-9]*$","description":"` + lang.Text("单独使用精确的 来源序号:版本序号:片号 引用", "Exact source:version:part reference, used alone") + `"},
"run_id":{"type":"string","pattern":"^[0-9a-f]{32}$"},
"path":{"type":"string","minLength":1,"maxLength":1024},
"keyword":{"type":"string","minLength":1,"maxLength":256,"pattern":"\\S"},
"offset":{"type":"integer","minimum":0,"default":0}}}`
}

type RecallArgs struct {
	RunID, Path, Keyword, Ref string
	Offset                    int
}

type RecallResult struct {
	JSON         string       `json:"-"`
	Received     func() error `json:"-"`
	receiptError SelectionError
}

type RecallContext func(context.Context, RecallArgs) (RecallResult, error)

var recallRunID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func ParseRecallArgs(raw json.RawMessage) (RecallArgs, error) {
	var a RecallArgs
	fields := map[string]any{"run_id": &a.RunID, "path": &a.Path, "keyword": &a.Keyword, "ref": &a.Ref, "offset": &a.Offset}
	if decodeTaskFields(raw, fields) != nil {
		return RecallArgs{}, InvalidSelection
	}
	if fields["ref"] == nil {
		if len(fields) != 4 || !validRecallRef(a.Ref) {
			return RecallArgs{}, InvalidSelection
		}
	} else if a.RunID == "" && a.Path == "" && a.Keyword == "" || a.Offset < 0 ||
		fields["run_id"] == nil && !recallRunID.MatchString(a.RunID) ||
		fields["path"] == nil && !validRecallPath(a.Path) ||
		fields["keyword"] == nil && (strings.TrimSpace(a.Keyword) == "" || len(a.Keyword) > 256) {
		return RecallArgs{}, InvalidSelection
	}
	return a, nil
}

func validRecallRef(ref string) bool {
	var source int64
	for i := range 3 {
		part, rest, more := strings.Cut(ref, ":")
		n, err := strconv.ParseInt(part, 10, 64)
		if more != (i < 2) || err != nil || part[0] < '1' || part[0] > '9' || i == 1 && n < source {
			return false
		}
		source, ref = n, rest
	}
	return true
}

// Match the shared history path grammar without consulting the live workspace.
func validRecallPath(path string) bool {
	if len(path) > 1024 || strings.TrimSpace(path) == "" || !filepath.IsLocal(path) ||
		strings.ContainsAny(path, "\\:") || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, "git~1") ||
			filepath.Separator == '\\' && strings.TrimRight(part, ". ") != part {
			return false
		}
	}
	return true
}

const RecallFailed SelectionError = "context_recall_failed"

// Only a complete page or a fixed error can cross the tool boundary.
func (recall RecallContext) Read(ctx context.Context, args RecallArgs) (RecallResult, error) {
	if recall == nil || ctx.Err() != nil {
		return RecallResult{}, PermissionUnsupported
	}
	page, err := recall(ctx, args)
	if err != nil || ctx.Err() != nil || len(page.JSON) > 10000 || !json.Valid([]byte(page.JSON)) || !ValidJSONUnicode([]byte(page.JSON)) {
		return RecallResult{}, RecallFailed
	}
	return page, nil
}

func (recall RecallContext) Hosted(ctx context.Context, args RecallArgs, deadline time.Time) TaskResult {
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	page, err := recall.Read(ctx, args)
	if err != nil {
		return TaskResult{Err: err}
	}
	return TaskResult{Recall: &page}
}

// ReceiptError keeps failure reporting specific to the registered tool.
func (p RecallResult) ReceiptError() SelectionError {
	if p.receiptError != "" {
		return p.receiptError
	}
	return RecallFailed
}

// The turn loop owns each receipt. A peer may see the newline while Write
// is still returning, so settle that exact reply before accepting its echo.
func (p RecallResult) Receipt(ctx context.Context, deadline time.Time, settle func() error) func(string) error {
	return func(echo string) error {
		if echo != p.JSON {
			return nil
		}
		if err := settle(); err != nil {
			return err
		}
		if ctx.Err() == nil && time.Now().Before(deadline) && p.Received() != nil {
			return p.ReceiptError()
		}
		return nil
	}
}
