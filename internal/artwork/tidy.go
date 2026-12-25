// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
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
// that did not finish left behind. It also forgets the fetches that failed
// so long ago that they are tried again when they are asked for.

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
// times each. Tidy returns how many files it removed. It reads the cache's
// folder a batch at a time, and keeps the keys of the old files alone, so
// that a large cache takes little memory to tidy.
func (c *Cache) Tidy(ctx context.Context, named func(ctx context.Context, yield func(address string)) error) (int, error) {
	c.forgetFailures()
	before := c.now().Add(-tidyAfter)
	removed := 0
	remove := func(name string) {
		if os.Remove(filepath.Join(c.dir, name)) == nil {
			removed++
		}
	}
	old := map[[keyBytes]byte]struct{}{} // the keys that old files are kept under
	err := c.eachOld(before, func(name string) {
		if strings.HasPrefix(name, tempPrefix) {
			remove(name)
		} else if key, ok := fileKey(name); ok {
			old[key] = struct{}{}
		}
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil || len(old) == 0 {
		return removed, err
	}
	if err := named(ctx, func(address string) { delete(old, keyOf(address)) }); err != nil {
		return removed, err
	}
	if len(old) == 0 {
		return removed, nil
	}
	// The old files again, of the keys that nothing named. A file kept
	// since is new, and stays.
	err = c.eachOld(before, func(name string) {
		if key, ok := fileKey(name); ok {
			if _, gone := old[key]; gone {
				remove(name)
			}
		}
	})
	return removed, err
}

// forgetFailures forgets the fetches that failed so long ago that they
// hold no other back. A picture that is not asked for again would otherwise
// stay in the list until the server stops.
func (c *Cache) forgetFailures() {
	c.servers.forget(c.now().Add(-serverPause))
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, f := range c.failed {
		if f.over(c.now()) {
			delete(c.failed, id)
		}
	}
}

// eachOld calls fn with the name of each regular file in the cache's
// folder that was last changed before before.
func (c *Cache) eachOld(before time.Time, fn func(name string)) error {
	return c.eachFile(func(info fs.FileInfo) {
		if info.ModTime().Before(before) {
			fn(info.Name())
		}
	})
}

// eachFile calls fn with each regular file in the cache's folder, which it
// reads a batch at a time.
func (c *Cache) eachFile(fn func(info fs.FileInfo)) error {
	dir, err := os.Open(c.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(1024)
		for _, e := range entries {
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
				fn(info)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// fileKey returns the key that a file of the cache is kept under, as
// Kind.files names it, and false for any other file.
func fileKey(name string) (key [keyBytes]byte, ok bool) {
	const n = 2 * keyBytes // the length of a key, in hexadecimal
	if len(name) <= n || name[n] != '.' && name[n] != '-' {
		return key, false
	}
	for _, r := range name[:n] {
		if !('0' <= r && r <= '9' || 'a' <= r && r <= 'f') {
			return key, false
		}
	}
	hex.Decode(key[:], []byte(name[:n]))
	return key, true
}
