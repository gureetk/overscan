// SPDX-License-Identifier: AGPL-3.0-or-later

// Package logging builds Overscan's structured logger.
package logging

import (
	"fmt"
	"io"
	"log/slog"

	"overscan.gureet.ca/internal/textclean"
)

// New returns a logger that writes to w at the given level (debug, info, warn
// or error, in any case) in the given format (text or json).
func New(level, format string, w io.Writer) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("log level %q: want debug, info, warn or error", level)
	}
	opts := &slog.HandlerOptions{Level: lvl}
	switch format {
	case "text":
		return slog.New(slog.NewTextHandler(w, opts)), nil
	case "json":
		// The text format quotes what it prints, and escapes the marks that
		// change the direction of text; JSON leaves them as they are.
		opts.ReplaceAttr = withoutMarks
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	}
	return nil, fmt.Errorf("log format %q: want text or json", format)
}

// withoutMarks takes the marks that change the direction of text out of the
// text of a record: its message and its values that are text or errors.
func withoutMarks(_ []string, a slog.Attr) slog.Attr {
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(textclean.Marks(a.Value.String()))
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok {
			if text, ok := errorText(err); ok {
				a.Value = slog.StringValue(textclean.Marks(text))
			}
		}
	}
	return a
}

// errorText returns err's text, and false if asking for it panics, as it
// does for a nil pointer that is an error: the log then shows it as it would
// without this.
func errorText(err error) (text string, ok bool) {
	defer func() {
		if recover() != nil {
			text, ok = "", false
		}
	}()
	return err.Error(), true
}
