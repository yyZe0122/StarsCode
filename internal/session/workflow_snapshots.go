package session

import "errors"

var workflowSnapshots = snapshotFiles{
	dir:      "workflow-snapshots",
	readErr:  errors.New("cannot read private workflow snapshot"),
	writeErr: errors.New("cannot publish private workflow snapshot"),
}

// WriteWorkflowSnapshot publishes the graph and all profiles as one private file.
func WriteWorkflowSnapshot(configDir string, data []byte) (string, error) {
	return workflowSnapshots.write(configDir, data)
}

// ReadWorkflowSnapshot checks the requested digest and never creates storage.
func ReadWorkflowSnapshot(configDir, digest string, limit int) ([]byte, error) {
	return workflowSnapshots.read(configDir, digest, limit)
}
