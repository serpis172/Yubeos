//go:build !linux

package privd

import "fmt"

// restoreFileFromSnapshot relies on openat2 and O_NOFOLLOW for the descriptor walk that makes the restore race-free,
// and the helper only ships for Linux (the NAS). Other platforms get a clear failure instead of a weaker copy.
func restoreFileFromSnapshot(string, string, string) (int64, error) {
	return 0, fmt.Errorf("restoring a file from a snapshot needs Linux")
}
