// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/gpu"
)

// stuckGPU makes an ffmpeg that notes that it started, and then hangs, as
// one does that waits on a graphics driver, and the options that test
// the graphics with it. It returns the file that the note goes in.
func stuckGPU(t *testing.T) (gpu.Options, string) {
	t.Helper()
	return stuckGPUWith(t, "exec ")
}

// stuckGPUWith is stuckGPU with the word that runs sleep: "exec " makes it
// ffmpeg itself, and "" leaves it a child that holds ffmpeg's output after
// ffmpeg is killed.
func stuckGPUWith(t *testing.T, run string) (gpu.Options, string) {
	t.Helper()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	path := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\necho started > '" + started + "'\n" + run + "'" + sleep + "' 60\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	dev := t.TempDir()
	if err := os.WriteFile(filepath.Join(dev, "renderD128"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return gpu.Options{FFmpeg: path, DevDir: dev}, started
}

// fileThere says whether the file is there.
func fileThere(path string) func() bool {
	return func() bool { _, err := os.Stat(path); return err == nil }
}

// runHub runs the hub until the returned function stops it, which waits
// for Run to return and reports whether it did within a while.
func runHub(t *testing.T, h *Hub) (stop func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return func() bool {
		cancel()
		select {
		case <-done:
			return true
		case <-time.After(10 * time.Second):
			return false
		}
	}
}

// TestRunTestsTheGraphicsAndEndsTheTest: the test of the graphics at start
// is Run's work, so Run does not return before it has ended, and a test
// that the stop cut short is not a result.
func TestRunTestsTheGraphicsAndEndsTheTest(t *testing.T) {
	h := newHarnessWith(t, 0, "http://provider.example", nil)
	opts, started := stuckGPU(t)
	h.hub.UseGPUTest(opts)
	stop := runHub(t, h.hub)
	waitFor(t, "the graphics test to start ffmpeg", fileThere(started))
	if !h.hub.GPUTesting() {
		t.Error("the test is not running")
	}
	if !stop() {
		t.Fatal("Run did not return")
	}
	if h.hub.GPUTesting() {
		t.Error("Run returned while the test ran")
	}
	if _, tested := h.hub.GPU(); tested {
		t.Error("a test cut short by the stop was taken for a result")
	}
	if logs := h.logs.String(); strings.Contains(logs, "no graphics for ffmpeg") {
		t.Errorf("the stop was logged as a finding: %s", logs)
	}
}

// A child of the graphics test's ffmpeg that holds its output does not keep
// the stop waiting.
func TestRunDoesNotWaitForAChildOfTheGraphicsTest(t *testing.T) {
	h := newHarnessWith(t, 0, "http://provider.example", nil)
	opts, started := stuckGPUWith(t, "")
	h.hub.UseGPUTest(opts)
	stop := runHub(t, h.hub)
	waitFor(t, "the graphics test to start ffmpeg", fileThere(started))
	if !stop() {
		t.Fatal("Run did not return")
	}
}

// TestTestGPUInBackground: a test asked for later runs once at a time, ends
// with the hub, and ends by itself at its limit.
func TestTestGPUInBackground(t *testing.T) {
	h := newHarnessWith(t, 0, "http://provider.example", nil)
	opts, started := stuckGPU(t)
	h.hub.gpuTest = opts
	if h.hub.TestGPUInBackground(0) {
		t.Error("a test started on a hub that does not run")
	}
	stop := runHub(t, h.hub)
	waitFor(t, "Run to start", func() bool {
		h.hub.mu.Lock()
		defer h.hub.mu.Unlock()
		return h.hub.runCtx != nil
	})
	if !h.hub.TestGPUInBackground(300 * time.Millisecond) {
		t.Fatal("no test started")
	}
	waitFor(t, "the graphics test to start ffmpeg", fileThere(started))
	if h.hub.TestGPUInBackground(0) {
		t.Error("a second test started while one ran")
	}
	// The limit ends it, and what it found is a result.
	waitFor(t, "the limit to end the test", func() bool { return !h.hub.GPUTesting() })
	found, tested := h.hub.GPU()
	if h.hub.GPUTesting() || !tested || found.Usable() {
		t.Errorf("after the limit: testing %v, tested %v, found %+v", h.hub.GPUTesting(), tested, found)
	}
	os.Remove(started)
	if !h.hub.TestGPUInBackground(0) {
		t.Fatal("no test started again")
	}
	waitFor(t, "the graphics test to start ffmpeg", fileThere(started))
	if !stop() {
		t.Fatal("Run did not return")
	}
	if h.hub.GPUTesting() {
		t.Error("Run returned while the test ran")
	}
	if h.hub.TestGPUInBackground(0) {
		t.Error("a test started on a hub that has stopped")
	}
}
