// SPDX-License-Identifier: MPL-2.0

package platform

import "golang.org/x/sys/windows"

// DocumentsDir is the user's Documents folder where Windows has it: it may
// be in OneDrive or on another disk. "" when Windows does not say.
func DocumentsDir() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return ""
	}
	return dir
}
