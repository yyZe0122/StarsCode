package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestWorkflowMediaArtifactProjection(t *testing.T) {
	c, s, child := artifactFixture(t, false)
	g := s.workflow.Graph
	for _, n := range g.Nodes {
		for _, ports := range [][]workflow.Port{n.Inputs, n.Outputs} {
			if len(ports) > 0 {
				ports[0].Modality = "image"
			}
		}
	}
	r, err := workflow.NewRuntime(child.TreeID, g)
	if err != nil {
		t.Fatal(err)
	}
	s.workflow, err = r.Start(1, child.RunID, workflow.Attempt{NodeID: "star", AttemptNo: 1})
	if err != nil {
		t.Fatal(err)
	}
	ref := providerapi.MediaRef{TreeID: child.TreeID, WorkspaceKey: workspaceKey(s.workspaceID), MediaID: session.NewID(),
		MIME: "image/webp", SHA256: strings.Repeat("a", 64), Bytes: providerapi.MaxImageBytes}
	s.seedMedia, s.seedPortID, s.media[ref.MediaID] = &ref, "doc", ref
	const item = `{"port_id":"doc","type_id":"draft","modality":"image"}`
	const seed = `[` + item + `,{"port_id":"meta","type_id":"draft","modality":"text","text":"notes"}]`
	publish := func(raw string) ([]workflow.Output, error) {
		return c.publishWorkflowSeed(t.Context(), s, s.workflow.Root, []byte(raw))
	}
	for _, bad := range []string{"[]", strings.Replace(seed, "doc", "other", 1), strings.Replace(seed, "draft", "other", 1),
		strings.Replace(seed, `"image"`, `"image","media_id":"fake"`, 1), strings.Replace(seed, `"image"`, `"image","path":""`, 1)} {
		if _, err := publish(bad); err == nil {
			t.Fatal("accepted a forged media declaration")
		}
	}
	out, err := publish(seed)
	if err != nil || len(out) != 2 || out[0].SHA256 != ref.SHA256 || out[0].Bytes != ref.Bytes || out[1].Bytes != 5 {
		t.Fatal("lost a mixed seed version", err)
	}
	r, err = s.workflow.Seed(2, s.workflow.Root, out)
	if err != nil {
		t.Fatal(err)
	}
	a, err := r.NextAttempt("write")
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := c.readWorkflowInputs(t.Context(), child.TreeID, a.Inputs)
	raw, _ := json.Marshal(inputs)
	want, _ := json.Marshal(a.Inputs)
	if err != nil || string(raw) != string(want) {
		t.Fatal("expected only pinned media metadata", err)
	}
	s.workflow, err = r.Admit(child.Seq, r.Root, child.TaskID, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.publishWorkflowResult(t.Context(), s, child, `{"outputs":[`+item+`]}`); err == nil {
		t.Fatal("planet registered its own media")
	}
	if _, _, err := c.publishWorkflowMediaResult(t.Context(), s, child, "", &ref); err == nil {
		t.Fatal("existing image substituted for fresh generation")
	}
	generated := ref
	generated.MediaID = session.NewID()
	if out, _, err := c.publishWorkflowMediaResult(t.Context(), s, child, "", &generated); err != nil || len(out) != 1 || out[0].SHA256 != generated.SHA256 {
		t.Fatal("host image was not mapped", err)
	}
}
