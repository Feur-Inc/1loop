// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"os"
	"testing"

	"1loop/internal/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Run(m)) }
