package session

// publishDir uses MoveFileEx with WRITE_THROUGH and no REPLACE_EXISTING.
func renameDirExclusive(src, dst string) error { return publishDir(src, dst) }
