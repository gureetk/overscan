// SPDX-License-Identifier: AGPL-3.0-or-later

package guide

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"overscan.gureet.ca/internal/store"
)

// Choosing a channel's guide by hand (D140): what it can be chosen from,
// suggestions of close names, and a search. A guide can be chosen from
// the channels that the enabled guides of the household's own list, and
// from the channels whose own sources' guides give them programmes.
// Suggestions are only offered, never applied: unlike matching (D139),
// they take names that are alike, not only the same.

const (
	// maxSuggestions caps the suggestions for one channel.
	maxSuggestions = 5
	// maxFound caps what a search finds.
	maxFound = 50
	// optionsKept is how long the index of options stays after its last
	// use, so that a page of suggestions and the searches after it share
	// one, and a large one does not stay in memory for ever.
	optionsKept = 10 * time.Minute
)

// Option is something that a channel's guide can be chosen from: a channel
// of a guide of the household's own, or a channel whose own source's guide
// gives it programmes, whose guide it would show as devices see it there.
type Option struct {
	GuideChannelID int64 // a guide's channel, 0 for a source's channel
	ChannelID      int64 // a source's channel, 0 for a guide's channel
	Names          []string
	XMLTVID        string
	GuideID        int64 // the guide of a guide's channel
	Guide          string
	SourceID       int64 // the source of a source's channel
	Source         string
	// Kept says, of a guide's channel, whether its guide holds its
	// programmes: whether a channel used it at the guide's last read.
	Kept bool
}

// Name returns the option's first name, or its guide ID if it has none.
func (o Option) Name() string {
	if len(o.Names) > 0 && o.Names[0] != "" {
		return o.Names[0]
	}
	return o.XMLTVID
}

// SuggestFor is a channel to suggest guides for.
type SuggestFor struct {
	ChannelID int64
	Name      string
	XMLTVID   string
	Category  string
}

// optionIndex holds the options, with the words of their names, for
// suggestions and search.
type optionIndex struct {
	*NameIndex
	options []Option
	used    time.Time
}

// newOptionIndex indexes the options, by their names and their guide IDs.
func newOptionIndex(options []Option) *optionIndex {
	x := &optionIndex{NameIndex: NewNameIndex(len(options)), options: options}
	for i, o := range options {
		x.Add(o.Names, "")
		x.add(i, idWords(o.XMLTVID))
		if c := idCountry(o.XMLTVID); c != "" {
			x.country[i] = c
		}
	}
	return x
}

// suggest returns the options whose names are close to a channel's, the
// closest first, at most limit of them.
func (x *optionIndex) suggest(c SuggestFor, limit int) []Option {
	_, place := likenessWords(c.Name)
	if place == "" {
		place = tagCountry(c.Category)
	}
	found := x.Close([]string{c.Name}, place, limit, func(i int) bool {
		return x.options[i].ChannelID != 0 && x.options[i].ChannelID == c.ChannelID
	})
	options := make([]Option, len(found))
	for i, o := range found {
		options[i] = x.options[o]
	}
	return options
}

// search returns the options whose names or guide IDs hold text, whatever
// its case and accents: those whose name is the text first, then those
// whose name starts with it, then the others, each in the options' order; at
// most limit of them.
func (x *optionIndex) search(text string, limit int) []Option {
	text = store.Fold(strings.TrimSpace(text))
	if text == "" {
		return nil
	}
	type hit struct {
		option int
		rank   int
	}
	var hits []hit
	for i, o := range x.options {
		rank := 4
		for _, name := range o.Names {
			n := store.Fold(name)
			switch {
			case n == text:
				rank = min(rank, 0)
			case strings.HasPrefix(n, text):
				rank = min(rank, 1)
			case strings.Contains(n, text):
				rank = min(rank, 2)
			}
		}
		if rank == 4 && strings.Contains(store.Fold(o.XMLTVID), text) {
			rank = 3
		}
		if rank < 4 {
			hits = append(hits, hit{i, rank})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(a.rank, b.rank) })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Option, len(hits))
	for i, h := range hits {
		out[i] = x.options[h.option]
	}
	return out
}

// loadOptions reads what a channel's guide can be chosen from: the
// enabled guides' channels, in the guides' order, then the channels whose
// own sources' guides give them programmes, in the sources' order.
func loadOptions(ctx context.Context, st *store.Store) ([]Option, error) {
	guides, err := st.Guides(ctx)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, g := range guides {
		names[g.ID] = g.Name
	}
	listed, err := st.ListedChannels(ctx)
	if err != nil {
		return nil, err
	}
	guided, err := st.GuidedChannels(ctx)
	if err != nil {
		return nil, err
	}
	options := make([]Option, 0, len(listed)+len(guided))
	for _, l := range listed {
		options = append(options, Option{GuideChannelID: l.ID, Names: l.Names, XMLTVID: l.XMLTVID, GuideID: l.GuideID,
			Guide: names[l.GuideID], Kept: l.Kept})
	}
	for _, c := range guided {
		options = append(options, Option{ChannelID: c.ID, Names: []string{c.Name}, XMLTVID: c.XMLTVID, SourceID: c.SourceID,
			Source: c.Source})
	}
	return options, nil
}

// optionIndex returns the index of options, building it if it was
// forgotten.
func (o *Own) optionIndex(ctx context.Context) (*optionIndex, error) {
	o.choicesMu.Lock()
	defer o.choicesMu.Unlock()
	now := o.now()
	if o.choices != nil && now.Sub(o.choices.used) < optionsKept {
		o.choices.used = now
		return o.choices, nil
	}
	options, err := loadOptions(ctx, o.store)
	if err != nil {
		return nil, err
	}
	o.choices = newOptionIndex(options)
	o.choices.used = now
	return o.choices, nil
}

// forgetOptions drops the index of options, which the guides or sources
// changed.
func (o *Own) forgetOptions() {
	o.choicesMu.Lock()
	o.choices = nil
	o.choicesMu.Unlock()
}

// Suggest returns, for each channel, the options whose names are close to
// its own, the closest first, at most limit of them (5 if limit is 0).
func (o *Own) Suggest(ctx context.Context, channels []SuggestFor, limit int) (map[int64][]Option, error) {
	if limit <= 0 || limit > maxSuggestions {
		limit = maxSuggestions
	}
	x, err := o.optionIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]Option, len(channels))
	for _, c := range channels {
		out[c.ChannelID] = x.suggest(c, limit)
	}
	return out, nil
}

// Search returns the options whose names or guide IDs hold text, at most
// limit of them (50 if limit is 0).
func (o *Own) Search(ctx context.Context, text string, limit int) ([]Option, error) {
	if limit <= 0 || limit > maxFound {
		limit = maxFound
	}
	x, err := o.optionIndex(ctx)
	if err != nil {
		return nil, err
	}
	return x.search(text, limit), nil
}
