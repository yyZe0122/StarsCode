package core

import (
	"cmp"
	"context"
	"maps"
	"path/filepath"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Native owners remain reserved until the final cascading purge. No
// unrelated tree is opened or replayed, including during archive cleanup.
func (c *Core) nativeDeleteRefs(ctx context.Context, target *treeState) ([]session.NativeDeleteRef, error) {
	refs, err := c.nativeBindings(target)
	if err != nil {
		return nil, err
	}
	for id := range refs {
		owner, err := c.log.NativeOwner(ctx, id)
		if err != nil || owner != target.view.TreeID {
			return nil, errStorage
		}
	}
	return slices.SortedFunc(maps.Values(refs), func(a, b session.NativeDeleteRef) int { return cmp.Compare(a.ID, b.ID) }), nil
}

func (c *Core) nativeBindings(s *treeState) (map[string]session.NativeDeleteRef, error) {
	if len(s.rootBackends) == 0 || !filepath.IsAbs(s.workspace) || !directoryIDPattern.MatchString(s.workspaceID) {
		return nil, errStorage
	}
	refs := make(map[string]session.NativeDeleteRef)
	// Temporary roles do not change the private session created for each backend.
	// A handoff registers the new backend even if delivery never succeeds.
	for key, bound := range s.rootBackends {
		if c.history[key.driver].official {
			continue
		}
		if key.driver != driver.NativeID || bound.initialRole == "" {
			return nil, errStorage
		}
		refs[key.ref] = session.NativeDeleteRef{
			ID: key.ref, Kind: bound.initialRole, Workspace: s.workspace, WorkspaceID: s.workspaceID,
		}
	}
	var worktrees string
	for id, node := range s.nodes {
		if id == s.view.TreeID || c.history[node.selection.Driver].official && !node.nativeStarted {
			continue
		}
		if node.selection.Driver != driver.NativeID && !node.nativeStarted {
			return nil, errStorage
		}
		// The private child always uses the host ID. The effective backend
		// may now refer to a different, official session.
		ref := session.NativeDeleteRef{
			ID: id, ParentID: node.parent, Kind: node.selection.Role,
			Workspace: s.workspace, WorkspaceID: s.workspaceID, AllowMissing: !node.started,
		}
		if owner := node.worktreeOwner; owner != "" {
			if c.ephemeral {
				return nil, errStorage
			}
			if worktrees == "" {
				// Match worktreeRoot's DOS/UNC spelling without probing any checkout.
				config, err := pathsecurity.RealPath(c.configDir)
				if err != nil {
					return nil, errStorage
				}
				worktrees = filepath.Join(config, "platform", "v2", "worktrees")
			}
			ref.Workspace = filepath.Join(worktrees, worktreeKey(s.view.TreeID, owner))
			ref.WorkspaceID = s.nodes[owner].retained.DirectoryID
			if ref.WorkspaceID == "" && (node.started || owner != id) {
				return nil, errStorage
			}
		}
		refs[ref.ID] = ref
	}
	return refs, nil
}
