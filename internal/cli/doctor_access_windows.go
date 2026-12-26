package cli

import "golang.org/x/sys/windows"

func doctorDirectoryAccess(path string, create bool) bool {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	access := uint32(windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE)
	if create {
		access |= windows.FILE_APPEND_DATA // FILE_ADD_SUBDIRECTORY on directories
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	return windows.CloseHandle(h) == nil
}
