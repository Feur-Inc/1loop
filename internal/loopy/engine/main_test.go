// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"os"
	"testing"

	"1loop/internal/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Run(m)) }
