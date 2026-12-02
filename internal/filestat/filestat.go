package filestat

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// RevisionIdentity returns the stable metadata used to distinguish one
// credential-file revision from another without reading credential contents.
func RevisionIdentity(path string, info os.FileInfo, identity string) string {
	value := fmt.Sprintf("%s\x00%d\x00%d", filepath.Clean(path), info.Size(), info.ModTime().UnixNano())
	if sec, nsec, ok := changeTime(info); ok {
		value += fmt.Sprintf("\x00%d\x00%d", sec, nsec)
	}
	value += fmt.Sprintf("\x00%d", info.Mode())
	if identity != "" {
		value += "\x00" + identity
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		value += fmt.Sprintf("\x00%d\x00%d", stat.Dev, stat.Ino)
	}
	return value
}

// Fingerprint hashes a credential-file revision identity.
func Fingerprint(path string, info os.FileInfo, identity string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(RevisionIdentity(path, info, identity))))
}

// SameRevision reports whether two stat results describe the same file and
// unchanged revision metadata.
func SameRevision(before, after os.FileInfo) bool {
	if !os.SameFile(before, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return false
	}
	beforeSec, beforeNsec, beforeOK := changeTime(before)
	afterSec, afterNsec, afterOK := changeTime(after)
	return beforeOK && afterOK && beforeSec == afterSec && beforeNsec == afterNsec
}
