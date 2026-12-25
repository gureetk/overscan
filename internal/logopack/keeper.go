// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"overscan.gureet.ca/internal/store"
)

// openFor is how long a pack stays open after a picture was read from it,
// so that the pictures of many channels are read without listing it for
// each.
const openFor = 30 * time.Second

// Keeper keeps the channels matched with the logo packs, and reads the
// pictures that they use.
type Keeper struct {
	store *store.Store
	log   *slog.Logger
	dir   string // of the packs' files
	wake  chan struct{}
	// changed is told after the channels were matched again, nil for
	// nothing.
	changed func()

	matching sync.Mutex // one match at a time

	mu     sync.Mutex // of the pack that is open
	open   *Pack
	opened string // its file
	close  *time.Timer

	choicesMu sync.Mutex // of the pictures to choose from (choose.go)
	choices   *choices
}

// NewKeeper returns a keeper of the packs whose files are in dir.
func NewKeeper(st *store.Store, log *slog.Logger, dir string) *Keeper {
	return &Keeper{store: st, log: log, dir: dir, wake: make(chan struct{}, 1)}
}

// OnChange makes the keeper call fn each time it has matched the channels
// with the packs, so that the logos' checks (D141) can follow at once. Call
// it before Run.
func (k *Keeper) OnChange(fn func()) { k.changed = fn }

// Changed says that sources, their channels or the guides that fill them
// changed, so that the channels are matched with the packs again.
func (k *Keeper) Changed() {
	select {
	case k.wake <- struct{}{}:
	default: // one is pending already
	}
}

// Run matches the channels with the packs at the start and each time that
// something changed, until ctx is done.
func (k *Keeper) Run(ctx context.Context) {
	defer k.shut()
	for {
		var again <-chan time.Time
		if err := k.Match(ctx); err != nil && ctx.Err() == nil {
			k.log.Error("cannot match the channels with the logo packs", "error", err)
			again = time.After(time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
		case <-again:
		}
	}
}

// Match matches the channels with the packs now. A pack earlier in their
// order comes first, and one that is off, or whose file is gone, has
// nothing. The logos chosen by hand follow their pictures into a pack's new
// file.
func (k *Keeper) Match(ctx context.Context) error {
	k.matching.Lock()
	defer k.matching.Unlock()
	k.forgetChoices()
	if err := k.keepPicks(ctx); err != nil {
		return err
	}
	packs, err := k.store.LogoPacks(ctx)
	if err != nil {
		return err
	}
	var on []store.LogoPack
	for _, p := range packs {
		if p.Enabled {
			on = append(on, p)
		}
	}
	matches, fits, err := k.match(ctx, on)
	if err != nil {
		return err
	}
	changed, err := k.store.SetLogoMatches(ctx, matches, fits)
	if err != nil {
		return err
	}
	if changed {
		byID, alone := 0, 0
		for _, m := range matches {
			switch m.How {
			case store.LogoByID:
				byID++
			case store.LogoByNameAlone:
				alone++
			}
		}
		k.log.Info("channels matched with the logo packs", "channels", len(matches), "by_guide_id", byID, "by_name_alone", alone)
	}
	if k.changed != nil {
		k.changed()
	}
	return nil
}

// match works out which picture of the packs, in their order, each channel
// takes, and, by pack and country, how many channels without one would find
// one in the countries that are not ticked.
func (k *Keeper) match(ctx context.Context, packs []store.LogoPack) ([]store.LogoMatch, map[int64]map[string]int, error) {
	if len(packs) == 0 {
		return nil, nil, nil
	}
	var left []channel
	if err := k.store.LogoCandidates(ctx, func(c store.LogoCandidate) { left = append(left, readChannel(c)) }); err != nil {
		return nil, nil, err
	}
	var matches []store.LogoMatch
	fits := map[int64]map[string]int{}
	for _, p := range packs {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		pack, err := Open(k.path(p.File))
		if err != nil {
			// The rest still count. The admin says that the file is gone.
			k.log.Warn("cannot read a logo pack", "pack", p.Name, "error", withoutPath(err))
			continue
		}
		x := newIndex(pack.Pictures)
		pack.Close()
		ticked := map[string]bool{}
		for _, c := range p.Places {
			ticked[c.Code] = c.Ticked
		}
		fits[p.ID] = map[string]int{}
		rest := left[:0]
		for _, c := range left {
			if i, how := x.match(c, ticked); how != "" {
				matches = append(matches, store.LogoMatch{ChannelID: c.id, PackID: p.ID, Address: address(p.ID, x.pictures[i]), How: how})
				continue
			}
			for _, place := range x.fits(c, ticked) {
				fits[p.ID][place]++
			}
			rest = append(rest, c)
		}
		left = rest
	}
	// The lists of the packs' pictures are garbage now: give their memory
	// back, as a guide's read does.
	debug.FreeOSMemory()
	return matches, fits, nil
}

// path returns the path of a pack's file, whose name the server chose.
func (k *Keeper) path(file string) string { return filepath.Join(k.dir, filepath.FromSlash(file)) }

// withoutPath returns an error about a file without the file's path.
func withoutPath(err error) error {
	var perr *fs.PathError
	if errors.As(err, &perr) {
		return perr.Err
	}
	return err
}

// Picture reads the picture that an address names. ErrGone says that its
// pack does not hold it any more, and so for a pack that was removed.
func (k *Keeper) Picture(ctx context.Context, address string) ([]byte, error) {
	at, ok := store.ParsePackPicture(address)
	if !ok {
		return nil, ErrGone
	}
	var data []byte
	err := k.withPack(ctx, at.PackID, func(p *Pack) error {
		var err error
		data, err = p.Read(at.Path, at.CRC)
		return err
	})
	return data, err
}

// withPack runs fn on a pack, which stays open for a while. ErrGone says
// that there is no such pack.
func (k *Keeper) withPack(ctx context.Context, id int64, fn func(p *Pack) error) error {
	name, file, err := k.store.LogoPackPath(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrGone
	}
	if err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.open == nil || k.opened != file {
		k.shutLocked()
		pack, err := Open(k.path(file))
		if err != nil {
			return fmt.Errorf("the logo pack %s cannot be read: %w", name, withoutPath(err))
		}
		k.open, k.opened = pack, file
		k.close = time.AfterFunc(openFor, k.shut)
	} else {
		k.close.Reset(openFor)
	}
	return fn(k.open)
}

// shut closes the pack that is open, if one is.
func (k *Keeper) shut() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.shutLocked()
}

func (k *Keeper) shutLocked() {
	if k.open == nil {
		return
	}
	k.close.Stop()
	k.open.Close()
	k.open, k.opened = nil, ""
}
