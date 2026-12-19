package core

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

// Match the public tool display, including retained-output markers.
// Private arguments and ToolEvidence never participate in this classification.
var (
	toolFailurePrefix = regexp.MustCompile(`(?i)^(failed|error|declined|interrupted|cancelled|timed_out|失败|错误|已拒绝|已中断)(\b|[：:\s\v\p{Z}\x{feff}]|$)`)
	toolUnknownPrefix = regexp.MustCompile(`(?i)^(unknown|unresolved|outcome_unknown|结果未知)(\b|[：:\s\v\p{Z}\x{feff}]|$)`)
	toolTruncatedText = regexp.MustCompile(`(?i)^(truncated|已截断)(\b|[：:\s\v\p{Z}\x{feff}]|$)|\[truncated\]$`)
	toolTruncatedLine = regexp.MustCompile(`(^|[\r\n\x{2028}\x{2029}])\.\.\.( output truncated | 输出已截断 |\[middle output omitted\])\.\.\.($|[\r\n\x{2028}\x{2029}])`)
)

// Match JavaScript String.trim, including BOM but excluding NEXT LINE.
func trimToolDisplay(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r)
	})
}

func toolIssues(text string, result bool) []string {
	text = trimToolDisplay(text)
	failure := toolFailurePrefix.MatchString(text)
	unknown := toolUnknownPrefix.MatchString(text)
	truncated := toolTruncatedText.MatchString(text) || toolTruncatedLine.MatchString(text)
	if strings.HasPrefix(text, "{") {
		var value map[string]any
		if json.Unmarshal([]byte(text), &value) == nil {
			unknown = value["status"] == "outcome_unknown" || value["error"] == "outcome_unknown"
			exit, _ := value["exit_code"].(float64)
			problem := value["error"]
			failure = problem != nil && problem != "" && problem != false && problem != float64(0) ||
				value["failed"] == true || value["status"] == "failed" || value["success"] == false ||
				value["is_error"] == true || value["isError"] == true || exit != 0
			// Native task bounds its public result before JSON encoding.
			body, _ := value["result"].(string)
			truncated = truncated || value["truncated"] == true || toolTruncatedLine.MatchString(trimToolDisplay(body))
		}
	}
	var issues []string
	switch {
	case unknown:
		issues = append(issues, "unknown")
	case failure && result:
		issues = append(issues, "failed")
	case failure:
		issues = append(issues, "error")
	}
	if truncated {
		issues = append(issues, "truncated")
	}
	return issues
}
