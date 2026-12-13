package session

// NativeDeleteRef describes a committed Native binding to check against the
// authoritative creation record. Only ID (hashed by the store) locates data.
// An isolated task may end before allocation. In that case Workspace names
// the reserved path, WorkspaceID is empty and any existing session must fail
// verification, even if its creation record names the reserved path.
type NativeDeleteRef struct {
	ID           string // Exact backend_ref, including a new root opened for handoff.
	ParentID     string // First parent task ID, empty for roots.
	Kind         string // Role at creation.
	Workspace    string // Expected execution directory, never a removal target.
	WorkspaceID  string // Committed identity of that directory.
	AllowMissing bool   // No task_start was ever committed. Only absence may be skipped.
}
