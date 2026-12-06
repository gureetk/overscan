// SPDX-License-Identifier: AGPL-3.0-or-later

package logging

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestJSONFormat(t *testing.T) {
	var buf bytes.Buffer
	log, err := New("INFO", "json", &buf)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("hello", "key", "value")
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %q", buf.String())
	}
	if line["msg"] != "hello" || line["key"] != "value" {
		t.Errorf("got %v", line)
	}
}

func TestLevelFilters(t *testing.T) {
	var buf bytes.Buffer
	log, err := New("warn", "text", &buf)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("quiet")
	log.Warn("loud")
	if out := buf.String(); strings.Contains(out, "quiet") || !strings.Contains(out, "loud") {
		t.Errorf("got %q", out)
	}
}

func TestInvalidSettings(t *testing.T) {
	if _, err := New("verbose", "text", &bytes.Buffer{}); err == nil {
		t.Error("no error for an unknown level")
	}
	if _, err := New("info", "xml", &bytes.Buffer{}); err == nil {
		t.Error("no error for an unknown format")
	}
}

// The JSON log keeps none of the marks that change the direction of text,
// in a message, a value or an error, which would make a line read
// otherwise than it is.
func TestJSONLogTakesDirectionMarksOut(t *testing.T) {
	var buf bytes.Buffer
	log, err := New("info", "json", &buf)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("a channel \u202eplays", "name", "Eve\u2066ning", "error", errors.New("bad \u200fanswer"))
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %q", buf.String())
	}
	if line["msg"] != "a channel plays" || line["name"] != "Evening" || line["error"] != "bad answer" {
		t.Errorf("got %v", line)
	}

	// The text format escapes them itself.
	buf.Reset()
	log, _ = New("info", "text", &buf)
	log.Info("a channel plays", "name", "Eve\u2066ning")
	if strings.ContainsRune(buf.String(), '\u2066') {
		t.Errorf("the text log holds a mark: %q", buf.String())
	}
}

// A value that is an error but cannot tell its text, a nil pointer that
// implements error, is logged as it would be without the cleaning, not a
// panic of the logger.
func TestJSONLogOfANilErrorValue(t *testing.T) {
	var buf bytes.Buffer
	log, err := New("info", "json", &buf)
	if err != nil {
		t.Fatal(err)
	}
	var missing *fs.PathError
	log.Info("a file", "error", missing)
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %q", buf.String())
	}
	if line["msg"] != "a file" {
		t.Errorf("got %v", line)
	}
}
