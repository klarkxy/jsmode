//go:build unix

package cli

import "golang.org/x/sys/unix"

func doctorDirectoryAccess(path string, want doctorAccess) bool {
	if want == doctorListWorkspace {
		return unix.Access(path, unix.R_OK|unix.X_OK) == nil
	}
	// Creating either a file or a subdirectory needs write and search
	// permission. Listing the parent directory is unnecessary.
	return unix.Access(path, unix.W_OK|unix.X_OK) == nil
}
