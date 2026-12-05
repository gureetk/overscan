// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Tidying the cache. A picture is kept under the key of its address, which
// changes when the address does, so a picture that nothing names any more
// would stay for good: a channel's old logo, the pictures of a source that
// was removed. Once a day the checker lets go of the pictures that nothing
// names and that were kept more than a day before, and of what writes
// that did not finish left behind.

const (
	// TidyEvery is how often the cache is tidied.
	TidyEvery = 24 * time.Hour
	// tidyAfter is how long a file is kept at least, so that a picture
	// fetched for something that is being added is not let go before
	// that is named.
	tidyAfter = 24 * time.Hour
	// tempPrefix starts the name of a file that is being written.
	tempPrefix = ".artwork-"
)

// Tidy removes the files of the pictures whose addresses named does not
// give, and those that writes left behind, of those that are older than a
// day. named gives every address that is in use, to yield, any number of
// times each. Tidy returns how many files it removed.
func (c *Cache) Tidy(ctx context.Context, named func(ctx context.Context, yield func(address string)) error) (int, error) {
	entries, err := os.ReadDir(c.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	before := c.now().Add(-tidyAfter)
	removed := 0
	old := map[string][]string{} // the old files, by the key they are kept under
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(before) {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, tempPrefix) {
			if os.Remove(filepath.Join(c.dir, name)) == nil {
				removed++
			}
			continue
		}
		if key, ok := fileKey(name); ok {
			old[key] = append(old[key], name)
		}
	}
	if len(old) == 0 {
		return removed, nil
	}
	if err := named(ctx, func(address string) { delete(old, Key(address)) }); err != nil {
		return removed, err
	}
	for _, names := range old {
		for _, name := range names {
			if os.Remove(filepath.Join(c.dir, name)) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// fileKey returns the key that a file of the cache is kept under, as
// Kind.files names it, and false for any other file.
func fileKey(name string) (string, bool) {
	const n = 24 // the length of a key
	if len(name) <= n || name[n] != '.' && name[n] != '-' {
		return "", false
	}
	for _, r := range name[:n] {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return "", false
		}
	}
	return name[:n], true
}
