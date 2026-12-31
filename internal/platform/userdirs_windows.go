// SPDX-License-Identifier: MPL-2.0

package platform

import "golang.org/x/sys/windows"

// systemDownloads asks Windows, where the user can move the folder to
// another drive.
func systemDownloads(string) string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DONT_VERIFY)
	if err != nil {
		return ""
	}
	return dir
}
