package tui

import (
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// A pinned turn may have a different current recipient. Neither a new
// connection to the same instance nor a new visit owns the old results.
type reviewTarget struct {
	client                                         *coreclient.Client
	stream                                         *coreStream
	workspace, instance, latest, handoff, archived string
	turn                                           coreRunView
	start                                          int64
	selection, recipient                           localipc.HandoffSelection
	profiles                                       bool
}

func (m *coreModel) reviewTarget() reviewTarget {
	h := m.client.Negotiated()
	return reviewTarget{
		client: m.client, stream: m.stream, workspace: m.cfg.Workspace, instance: h.InstanceID,
		turn: m.turnView(), start: m.root.StartSeq, selection: m.root.Selection, archived: m.root.ArchivedAt,
		latest: m.binding.runID, recipient: m.binding.selection, handoff: m.binding.handoffState,
		profiles: h.Supports(localipc.GroupProfiles),
	}
}
