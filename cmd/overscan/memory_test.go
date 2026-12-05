// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"log/slog"
	"math"
	"runtime/debug"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/config"
)

// TestLimitMemory checks that the configuration's memory limit is set at
// start, and that without one the runtime's stays as it was.
func TestLimitMemory(t *testing.T) {
	before := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(before) })
	debug.SetMemoryLimit(math.MaxInt64)

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	limitMemory(config.Config{}, log)
	if got := debug.SetMemoryLimit(-1); got != math.MaxInt64 || logs.Len() != 0 {
		t.Errorf("without a limit: %d, logged %q", got, logs.String())
	}
	limitMemory(config.Config{MemoryLimit: "384MiB"}, log)
	if got := debug.SetMemoryLimit(-1); got != 384<<20 || !strings.Contains(logs.String(), `msg="memory limit set" mib=384`) {
		t.Errorf("with 384MiB: %d, logged %q", got, logs.String())
	}
}
