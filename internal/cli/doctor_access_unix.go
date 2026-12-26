//go:build unix

package cli

import "golang.org/x/sys/unix"

func doctorDirectoryAccess(path string, create bool) bool {
	access := uint32(unix.R_OK | unix.X_OK)
	if create {
		access |= unix.W_OK
	}
	return unix.Access(path, access) == nil
}
