// SPDX-License-Identifier: AGPL-3.0-or-later

package artwork

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Keeping the cache within a limit (D182). Pictures that are still named
// stay until the cache holds more than its limit; the ones that were asked
// for the longest ago then go, until it holds nine tenths of it. They are
// fetched again if they are asked for. A picture's file is given the time
// that it was last asked for, to the day, so that the order needs no list
// of its own.

// usedEvery is how old the time of a picture's file must be for a request
// to give it a new one.
const usedEvery = 24 * time.Hour

// Limit keeps the cache within a number of bytes from now on, 0 for no
// limit. It is called before the cache is used.
func (c *Cache) Limit(bytes int64) { c.limit = bytes }

// used notes that a picture was asked for.
func (c *Cache) used(file string) {
	if c.limit <= 0 {
		return
	}
	now := c.now()
	if info, err := os.Stat(file); err == nil && now.Sub(info.ModTime()) >= usedEvery {
		_ = os.Chtimes(file, now, now) // at worst, it goes early
	}
}

// grew notes that a picture was kept, and brings the cache back within its
// limit if that took it past. The first one measures what the cache held
// before.
func (c *Cache) grew(bytes int64) {
	if c.limit <= 0 {
		return
	}
	c.mu.Lock()
	c.added += bytes
	due := !c.trimming && (!c.measured || c.held+c.added > c.limit)
	if due {
		c.trimming, c.added = true, 0
	}
	c.mu.Unlock()
	if !due {
		return
	}
	held, files, err := c.trim()
	c.mu.Lock()
	c.trimming = false
	if err == nil {
		c.measured, c.held = true, held
	}
	c.mu.Unlock()
	switch {
	case err != nil:
		c.log.Error("cannot keep the cache of pictures within its limit", "error", err)
	case files > 0:
		c.log.Info("pictures asked for the longest ago let go, to keep within the limit", "files", files, "mib", held>>20, "limit_mib", c.limit>>20)
	}
}

// trim removes the pictures asked for the longest ago if the cache holds
// more than its limit, until it holds nine tenths of it. It returns the
// bytes that the cache holds then, and how many files it removed. It counts
// the bytes by the hour of the files' times first, so that a large cache
// takes little memory to trim.
func (c *Cache) trim() (held int64, files int, err error) {
	hour := func(info fs.FileInfo) int64 { return info.ModTime().Unix() / 3600 }
	hours := map[int64]int64{}
	err = c.eachFile(func(info fs.FileInfo) {
		if _, ok := fileKey(info.Name()); ok {
			hours[hour(info)] += info.Size()
			held += info.Size()
		}
	})
	if err != nil || held <= c.limit {
		return held, 0, err
	}
	target := c.limit / 10 * 9
	last, left := int64(0), held
	for _, h := range slices.Sorted(maps.Keys(hours)) {
		if last = h; left-hours[h] <= target {
			break
		}
		left -= hours[h]
	}
	// Every file of the hours before the last, and as many of the last as
	// it takes.
	most := left - target
	err = c.eachFile(func(info fs.FileInfo) {
		h := hour(info)
		if _, ok := fileKey(info.Name()); !ok || h > last || h == last && most <= 0 {
			return
		}
		if err := os.Remove(filepath.Join(c.dir, info.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
		held -= info.Size()
		files++
		if h == last {
			most -= info.Size()
		}
	})
	return held, files, err
}
