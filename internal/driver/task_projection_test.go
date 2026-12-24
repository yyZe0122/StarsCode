package driver

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestTaskProjectionSingleAndBatch(t *testing.T) {
	prefix := strings.Repeat("界", MaxTaskResultBytes/3-1)
	node := AdmittedNode{ParentRef: ParentRef{TaskID: "child"}, Selection: Selection{
		Model: "work/m", Driver: NativeID, BackendRef: "PRIVATE"}, Effort: new(""), Workspace: "PRIVATE"}
	missing := providerapi.NewFailure("credential_missing")
	missing.File = "agent.json"
	cases := []struct {
		out    TaskResult
		status string
		want   map[string]string
	}{
		{TaskResult{Node: node, Text: prefix + "🌟end"}, "completed",
			map[string]string{"result": prefix, "task_id": "child", "model": "work/m", "driver": NativeID, "effort": ""}},
		{TaskResult{Text: prefix + "界"}, "completed", map[string]string{"result": prefix + "界"}},
		{TaskResult{Err: taskDenied}, "denied", map[string]string{"error": "permission_denied", "result": ""}},
		{TaskResult{Err: context.Canceled}, "cancelled", map[string]string{"error": "cancelled", "result": ""}},
		{TaskResult{Err: errors.New("PRIVATE")}, "failed", map[string]string{"error": "task_failed", "result": ""}},
		{TaskResult{Err: providerapi.WithFailure(errors.New("PRIVATE"), missing)},
			"failed", map[string]string{"error": "credential_missing", "result": ""}},
		{TaskResult{Node: node, Text: "PRIVATE", StartReason: "PRIVATE"}, "failed",
			map[string]string{"error": "task_start_failed", "result": "", "task_id": "child", "model": "work/m", "driver": NativeID, "effort": ""}},
	}
	var batch TaskBatch
	for _, tc := range cases {
		batch.work = append(batch.work, TaskWork{Deadline: time.Now().Add(time.Minute)})
		batch.results = append(batch.results, tc.out)
	}
	var page struct{ Results []map[string]any }
	raw := batch.Text("en", nil)
	if strings.Contains(raw, "PRIVATE") || json.Unmarshal([]byte(raw), &page) != nil || len(page.Results) != len(cases) {
		t.Fatal("invalid batch")
	}
	for i, tc := range cases {
		task := tc.out.ProjectTask("en", "task_failed")
		var single map[string]string
		if json.Unmarshal([]byte(task.HostedJSON("")), &single) != nil || !maps.Equal(single, tc.want) || (task.Err == nil) != (tc.status == "completed") {
			t.Fatalf("wrong single result %d", i)
		}
		row := page.Results[i]
		if row["index"] != float64(i) || row["status"] != tc.status || (row["truncated"] == true) != (i == 0) {
			t.Fatalf("wrong batch metadata %d", i)
		}
		for key, value := range tc.want {
			if row[key] != value {
				t.Fatalf("wrong %s in row %d", key, i)
			}
		}
	}
}
