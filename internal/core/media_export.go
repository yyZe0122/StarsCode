package core

import (
	"errors"
	"os"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func (c *Core) MediaExport(p localipc.MediaExportParams) (localipc.MediaExportResult, error) {
	var result localipc.MediaExportResult
	if c.ephemeral {
		return result, localipc.CommandError("unsupported_command")
	}
	err := c.withMediaScope(c.life, p.Workspace, p.TreeID, func(key string, s *treeState) error {
		if s == nil {
			return errMediaNotFound
		}
		ref, ok := s.generatedImage(p.MediaID)
		if !ok || ref.IsVideo() {
			return errMediaNotFound
		}
		// Save into the root's recorded workspace, independent of the
		// generating node's execution directory and tool permissions.
		workspace, _, id, err := gitDirectory(s.workspace)
		if err != nil || id != s.workspaceID {
			return errMediaNotFound
		}
		config, err := pathsecurity.RealPath(c.configDir)
		if err != nil {
			return errStorage
		}
		data, err := c.media.Read(key, p.TreeID, ref)
		if err != nil {
			return mediaError(err)
		}
		err = tools.ExportMedia(c.life, workspace, config, p.RelativePath, data)
		switch {
		case errors.Is(err, os.ErrExist):
			return localipc.CommandError("export_conflict")
		case errors.Is(err, os.ErrPermission):
			return localipc.CommandError("permission_denied")
		case errors.Is(err, os.ErrInvalid), errors.Is(err, os.ErrNotExist):
			return localipc.CommandError("invalid_path")
		case err != nil:
			return errStorage
		}
		result = localipc.MediaExportResult{MediaID: ref.MediaID, Bytes: ref.Bytes, SHA256: ref.SHA256}
		return nil
	})
	return result, err
}
