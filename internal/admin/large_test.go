// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"strings"
	"testing"
	"time"

	"overscan.gureet.ca/internal/catalog"
	"overscan.gureet.ca/internal/library"
	"overscan.gureet.ca/internal/source"
	"overscan.gureet.ca/internal/store"
)

// A source's page and a test of a source say when it lists more
// than Overscan keeps of one (D205), and say nothing of it otherwise.
func TestMoreThanKept(t *testing.T) {
	src := store.Source{ID: 1, Name: "main", Type: source.TypeXtream, Enabled: true, Channels: catalog.MaxChannels}
	live, _ := kindOf(src, "live")
	films, _ := kindOf(src, "movies")
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	d := sourcePage{}
	d.Source = src
	d.RefreshedAt = now
	d.Now = now
	d.Films = store.LibraryRead{ReadAt: now, Titles: 900}
	d.Brings = []bringSummary{
		{Kind: live, Listed: 3, Ticked: 3, In: 3, Items: 230_000, Brought: 230_000, Most: catalog.MaxChannels},
		{Kind: films, Listed: 2, Ticked: 1, In: 1, OnlyTicked: true, Items: 1_000, Brought: 950, Most: library.MaxTitles},
	}
	rows := d.bringRows()
	if got := rows[0]; !strings.HasPrefix(got.Text, "200,000 of 230,000") || got.Bad ||
		got.Note != "Overscan keeps 200,000 channels of one source, the first that it lists. 30,000 more did not fit: leave out categories that nobody watches to make room." {
		t.Errorf("channels: %+v", got)
	}
	// 50 films of a ticked category are not there yet, as after a tick.
	if got := rows[1]; got.Note != "" {
		t.Errorf("films: %+v", got)
	}

	// What the API gives as over.
	if live, films := d.Brings[0].Over(d.Channels), d.Brings[1].Over(d.Films.Titles); live != 30_000 || films != 0 {
		t.Errorf("%d channels and %d films are over", live, films)
	}

	form := sourceForm{Settings: source.Settings{Type: source.TypeM3U}, Tested: &catalog.Tested{Channels: 230_000}}
	if got := form.Found(); !strings.Contains(got, "it lists 230,000 channels. Overscan keeps 200,000 of one source") {
		t.Errorf("a test says %q", got)
	}
	form.Tested.Channels = catalog.MaxChannels
	if got := form.Found(); strings.Contains(got, "keeps") {
		t.Errorf("a test of one that fits says %q", got)
	}
}
