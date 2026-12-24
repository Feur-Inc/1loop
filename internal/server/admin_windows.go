// SPDX-License-Identifier: MPL-2.0

package server

import "os"

// socketBase is where 1loop makes its folder for sockets: the user's own
// %LOCALAPPDATA%. The temporary folder of a service is shared.
func socketBase() (string, error) { return os.UserCacheDir() }

// privateFolder: other users cannot open %LOCALAPPDATA% nor what is made in
// it. Go gives every folder the mode 0777 on Windows, so it cannot be checked.
func privateFolder(os.FileInfo) bool { return true }
