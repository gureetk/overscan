// SPDX-License-Identifier: AGPL-3.0-or-later

package hub

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"overscan.gureet.ca/internal/store"
)

// An input's address holds a secret that ffmpeg names whole when it cannot
// open it; none of it reaches the log, the last words that a failed run
// reports, or an error.
const secretInput = "http://127.0.0.1:41234/in/0123456789abcdef0123456789abcdef"

func TestMessagesHideInputSecrets(t *testing.T) {
	var logs syncBuffer
	m := &messageTail{log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		about: []any{"title", "The Long Field"}}
	io.WriteString(m, "["+"http @ 0x1] HTTP error 404 Not Found\n"+secretInput+": Server returned 404 Not Found\n")
	io.WriteString(m, "Error opening input file "+secretInput+".")
	for _, got := range []string{m.String(), logs.String()} {
		if strings.Contains(got, "0123456789abcdef") {
			t.Errorf("a secret in %q", got)
		}
	}
	if got := m.String(); !strings.Contains(got, "http://127.0.0.1:41234/in/…: Server returned 404 Not Found") ||
		!strings.Contains(got, "Error opening input file http://127.0.0.1:41234/in/….") {
		t.Errorf("last messages %q", got)
	}
}

// A line that is too long to keep is cut where the log cuts it, and what
// follows is not kept, so that a secret that the cut splits shows no part
// of itself; the line after it is kept.
func TestMessagesHideASecretThatALongLineCuts(t *testing.T) {
	var logs syncBuffer
	m := &messageTail{log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	io.WriteString(m, strings.Repeat("x", 280)+" http://127.0.0.1:41234/in/0123456789abcdef01")
	io.WriteString(m, "23456789abcdef0123456789abcdef and more\nthe next line\n")
	got := m.String()
	for _, part := range []string{"0123456789", "23456789abcdef", "abcdef0123"} {
		if strings.Contains(got, part) || strings.Contains(logs.String(), part) {
			t.Errorf("part %q of a secret in %q", part, got)
		}
	}
	if !strings.HasSuffix(got, "| the next line") {
		t.Errorf("last messages %q", got)
	}
	// An address that ends where the text does, cut short, is hidden too.
	m = &messageTail{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	io.WriteString(m, "Error opening http://127.0.0.1:41234/in/0123456789abcdef01")
	if got := m.String(); strings.Contains(got, "0123456789") {
		t.Errorf("a cut secret in %q", got)
	}
}

func TestProbeErrorHidesInputSecret(t *testing.T) {
	h := newHarnessWith(t, 0, "http://provider.example", nil)
	path := filepath.Join(t.TempDir(), "ffprobe")
	script := "#!/bin/sh\necho '" + secretInput + ": Server returned 404 Not Found' >&2\nexit 1\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	h.hub.UseFFprobe(path)
	_, err := h.hub.runProbe(context.Background(), []string{"-i", secretInput})
	if err == nil || strings.Contains(err.Error(), "0123456789abcdef") || !strings.Contains(err.Error(), "/in/…: Server returned 404") {
		t.Errorf("error %v", err)
	}
}

// Each way that ffmpeg tries to make a film reads the file at an address of
// its own.
func TestEachFilmAttemptHasItsOwnInput(t *testing.T) {
	h, notes := filmGPU(t, "decode=fail,upload=fail", intel)
	filmProfile(t, h.hub.store)
	h.files.mu.Lock()
	h.files.content = makeMedia(t, realFFmpeg(t), 4, "1280x720", []string{"-c:v", "libx264", "-preset", "ultrafast", "-g", "50"}, "aac")
	h.files.mu.Unlock()
	if _, err := h.hub.store.SetTitlesTranscode(context.Background(), []int64{h.film.TitleID}, store.Transcode{Profile: "small"}); err != nil {
		t.Fatal(err)
	}
	if got := playFilm(t, h); !strings.HasPrefix(got, markSoftware) {
		t.Fatalf("sent %.20q", got)
	}
	b, err := os.ReadFile(notes)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`-i (http://127\.0\.0\.1:\d+/in/[0-9a-f]{32})`)
	var inputs []string
	for line := range strings.Lines(string(b)) {
		if m := re.FindStringSubmatch(line); m != nil {
			inputs = append(inputs, m[1])
		}
	}
	if len(inputs) != 3 {
		t.Fatalf("inputs %v, want one for each of three runs: %s", inputs, b)
	}
	slices.Sort(inputs)
	if inputs[0] == inputs[1] || inputs[1] == inputs[2] {
		t.Errorf("runs shared an input: %v", inputs)
	}
}
