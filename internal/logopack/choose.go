// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"overscan.gureet.ca/internal/guide"
	"overscan.gureet.ca/internal/store"
)

// Choosing a channel's logo from the packs by hand (D179): what a pack's
// pictures are called, a search in them, and those whose names are close to
// a channel's. Close names are only offered, never applied, as a guide's are
// (D140).

const (
	// maxFound caps what a search finds.
	maxFound = 60
	// maxSuggestions caps the close names for one channel.
	maxSuggestions = 6
	// maxIndexed is how many pictures close names are looked for in, the
	// first packs' first, so that a server full of large packs does not
	// hold the names of all of them.
	maxIndexed = 100_000
	// choicesKept is how long the names stay in memory after their last
	// use, so that the pages that need them share them.
	choicesKept = 10 * time.Minute
)

// Choice is a picture of a pack that a channel's logo can be.
type Choice struct {
	store.PackPicture
	Pack  string // the pack's name
	Place string // the code of the country that it shows, "" for none
}

// Name returns the picture's name: its file's, without the extension.
func (c Choice) Name() string { return stem(c.Path) }

func stem(at string) string { return strings.TrimSuffix(path.Base(at), path.Ext(at)) }

// address returns the address of a pack's picture.
func address(pack int64, p Picture) string { return packPicture(pack, p).Address() }

func packPicture(pack int64, p Picture) store.PackPicture {
	return store.PackPicture{PackID: pack, CRC: p.CRC, Path: p.Path}
}

// choices are the pictures of the packs that are on, by their names.
type choices struct {
	index  *guide.NameIndex
	all    []Choice       // those of the countries that most channels show first
	places map[string]int // how many channels show each country
	drop   *time.Timer
}

// each calls fn with each pack that is on and can be read, in their order,
// until it returns false.
func (k *Keeper) each(ctx context.Context, fn func(p store.LogoPack, pack *Pack) bool) error {
	packs, err := k.store.LogoPacks(ctx)
	if err != nil {
		return err
	}
	for _, p := range packs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !p.Enabled {
			continue
		}
		pack, err := Open(k.path(p.File))
		if err != nil {
			continue // Match says so in the log, and the admin on its page
		}
		more := fn(p, pack)
		pack.Close()
		if !more {
			break
		}
	}
	return nil
}

// loadChoices returns the pictures to choose from, reading the packs' lists
// if they were forgotten.
func (k *Keeper) loadChoices(ctx context.Context) (*choices, error) {
	k.choicesMu.Lock()
	defer k.choicesMu.Unlock()
	if c := k.choices; c != nil {
		c.drop.Reset(choicesKept)
		return c, nil
	}
	c := &choices{places: map[string]int{}}
	err := k.store.LogoCandidates(ctx, func(ch store.LogoCandidate) {
		if place := Place(ch); place != "" {
			c.places[place]++
		}
	})
	if err != nil {
		return nil, err
	}
	err = k.each(ctx, func(p store.LogoPack, pack *Pack) bool {
		for _, pic := range pack.Pictures {
			if len(c.all) == maxIndexed {
				return false
			}
			c.all = append(c.all, Choice{packPicture(p.ID, pic), p.Name, readPicture(pic).place})
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	// Of pictures as close, the index gives the first added: one of a
	// country that the channels here show, and then one of none.
	near := func(place string) int {
		if place == "" {
			return 1
		}
		return 2 * c.places[place]
	}
	slices.SortStableFunc(c.all, func(a, b Choice) int { return cmp.Compare(near(b.Place), near(a.Place)) })
	c.index = guide.NewNameIndex(len(c.all))
	for _, one := range c.all {
		c.index.Add([]string{store.Fold(stem(one.Path))}, one.Place)
	}
	c.drop = time.AfterFunc(choicesKept, k.forgetChoices)
	k.choices = c
	return c, nil
}

// forgetChoices drops the pictures to choose from, which the packs changed,
// or which were not used for a while.
func (k *Keeper) forgetChoices() {
	k.choicesMu.Lock()
	defer k.choicesMu.Unlock()
	if k.choices != nil {
		k.choices.drop.Stop()
		k.choices = nil
	}
}

// Suggest returns, for each channel, by its ID, the pictures whose names are
// close to its own or its guide's, the closest first, at most limit of them
// (6 if limit is 0).
func (k *Keeper) Suggest(ctx context.Context, channels []store.LogoCandidate, limit int) (map[int64][]Choice, error) {
	if limit <= 0 || limit > maxSuggestions {
		limit = maxSuggestions
	}
	c, err := k.loadChoices(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]Choice, len(channels))
	for _, ch := range channels {
		if _, done := out[ch.ID]; done {
			continue // a channel of several lineups
		}
		names := []string{store.Fold(ch.Name)}
		for _, n := range ch.GuideNames {
			names = append(names, store.Fold(n))
		}
		for _, i := range c.index.Close(names, Place(ch), limit, nil) {
			out[ch.ID] = append(out[ch.ID], c.all[i])
		}
	}
	return out, nil
}

// Place returns the code of the country that a channel shows, "" for none.
func Place(c store.LogoCandidate) string { return readChannel(c).place }

// searchText returns a text's words, in lower case and without accents, with
// a space between two and none around them.
func searchText(text string) string {
	return strings.Join(strings.FieldsFunc(store.Fold(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '+'
	}), " ")
}

// Search returns the pictures whose names or folders hold the words of text,
// whatever their case and accents, at most limit of them (60 if limit is 0),
// and whether there are more: those named so first, then those whose names
// start with it, then those that hold it, then the others, each in the
// packs' order, but those of place, a country's code, first, and then those
// of the countries that the channels here show.
func (k *Keeper) Search(ctx context.Context, text, place string, limit int) ([]Choice, bool, error) {
	if limit <= 0 || limit > maxFound {
		limit = maxFound
	}
	text = searchText(text)
	if text == "" {
		return nil, false, nil
	}
	words := strings.Fields(text)
	known, err := k.loadChoices(ctx)
	if err != nil {
		return nil, false, err
	}
	var ranks [12][]Choice
	more := false
	err = k.each(ctx, func(p store.LogoPack, pack *Pack) bool {
		for _, pic := range pack.Pictures {
			rank := searchRank(pic.Path, text, words)
			if rank < 0 {
				continue
			}
			c := Choice{packPicture(p.ID, pic), p.Name, readPicture(pic).place}
			switch rank *= 3; {
			case c.Place == place:
			case known.places[c.Place] > 0:
				rank++
			default:
				rank += 2
			}
			if len(ranks[rank]) == limit {
				more = true
				continue
			}
			ranks[rank] = append(ranks[rank], c)
		}
		return true
	})
	if err != nil {
		return nil, false, err
	}
	found := slices.Concat(ranks[:]...)
	if len(found) > limit {
		found, more = found[:limit], true
	}
	return found, more, nil
}

// searchRank returns how well a picture's path fits a search, 0 the best, -1
// for not at all.
func searchRank(at, text string, words []string) int {
	name := searchText(stem(at))
	switch {
	case name == text:
		return 0
	case strings.HasPrefix(name, text):
		return 1
	case strings.Contains(name, text):
		return 2
	}
	whole := searchText(at)
	for _, w := range words {
		if !strings.Contains(whole, w) {
			return -1
		}
	}
	return 3
}

// Choice returns the picture that an address names, or ErrGone if its pack
// does not hold it any more.
func (k *Keeper) Choice(ctx context.Context, address string) (Choice, error) {
	at, ok := store.ParsePackPicture(address)
	if !ok {
		return Choice{}, ErrGone
	}
	name, _, err := k.store.LogoPackPath(ctx, at.PackID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = ErrGone
		}
		return Choice{}, err
	}
	c := Choice{PackPicture: at, Pack: name}
	err = k.withPack(ctx, at.PackID, func(p *Pack) error {
		pic, ok := p.find(at.Path)
		if !ok || pic.CRC != at.CRC {
			return ErrGone
		}
		c.Place = readPicture(pic).place
		return nil
	})
	return c, err
}

// Find returns the addresses of pictures of the pack of a name, by their
// paths there; those that it lacks are left out, and so are all of them
// without a pack of that name.
func (k *Keeper) Find(ctx context.Context, name string, paths []string) (map[string]string, error) {
	packs, err := k.store.LogoPacks(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	i := slices.IndexFunc(packs, func(p store.LogoPack) bool { return p.Name == name })
	if i < 0 {
		return out, nil
	}
	pack, err := Open(k.path(packs[i].File))
	if err != nil {
		k.log.Warn("cannot read a logo pack", "pack", name, "error", withoutPath(err))
		return out, nil
	}
	defer pack.Close()
	for _, at := range paths {
		if pic, ok := pack.find(at); ok {
			out[at] = address(packs[i].ID, pic)
		}
	}
	return out, nil
}

// keepPicks makes the logos chosen by hand follow their pictures. In a
// pack's new file, a picture is the one at its path, whose content may have
// changed, or else the one of the same content, wherever it is now. A
// channel whose picture the pack lacks finds its logo by itself again; one
// whose pack cannot be read keeps its choice, until its file is uploaded
// again.
func (k *Keeper) keepPicks(ctx context.Context) error {
	picks := map[int64][]store.PackPicture{}
	err := k.store.PackPicks(ctx, func(address string, _ int) {
		if p, ok := store.ParsePackPicture(address); ok {
			picks[p.PackID] = append(picks[p.PackID], p)
		}
	})
	if err != nil || len(picks) == 0 {
		return err
	}
	packs, err := k.store.LogoPacks(ctx)
	if err != nil {
		return err
	}
	moved := map[string]string{}
	lost := 0
	for _, p := range packs {
		chosen := picks[p.ID]
		if len(chosen) == 0 {
			continue
		}
		pack, err := Open(k.path(p.File))
		if err != nil {
			continue
		}
		for _, at := range chosen {
			pic, ok := pack.find(at.Path)
			if !ok {
				i := slices.IndexFunc(pack.Pictures, func(o Picture) bool { return o.CRC == at.CRC })
				if ok = i >= 0; ok {
					pic = pack.Pictures[i]
				}
			}
			switch {
			case !ok:
				moved[at.Address()] = ""
				lost++
			case pic.Path != at.Path || pic.CRC != at.CRC:
				moved[at.Address()] = address(p.ID, pic)
			}
		}
		pack.Close()
	}
	if len(moved) == 0 {
		return nil
	}
	if err := k.store.MovePackPicks(ctx, moved, time.Now()); err != nil {
		return err
	}
	k.log.Info("logos chosen by hand followed their packs", "moved", len(moved)-lost, "gone", lost)
	return nil
}
