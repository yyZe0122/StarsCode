//go:build darwin || linux

package session

func replacePrivateFile(from, to string) error { return replaceMeta(from, to) }
