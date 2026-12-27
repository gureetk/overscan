// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Which programmes of the guide a recording that repeats takes (D194).

// repeatSlack is how far from its time a weekly programme may begin: less
// than this. Matches run late, and the last of a season begins early.
const repeatSlack = time.Hour

// Showing is a programme that a repeat takes, and what it keeps of it in
// mind: the episode, or the showing itself.
type Showing struct {
	Programme
	Episode string
}

// Takes reports whether a programme of its channel is one that the repeat
// takes: one of its show and, for a weekly one, on its day and at about its
// time, by the clock of loc.
func (r RecordingRepeat) Takes(p Programme, loc *time.Location) bool {
	if showName(p.Title) != showName(r.Title) {
		return false
	}
	_, _, ok := r.week(p.Start, loc)
	return ok || r.Kind == RepeatSeries
}

// week returns the week of a weekly repeat that a time belongs to, as the
// day that it is meant for, and how far from its time it is.
func (r RecordingRepeat) week(start time.Time, loc *time.Location) (day time.Time, off time.Duration, ok bool) {
	start = start.In(loc)
	for _, d := range []int{-1, 0, 1} {
		// The day before or after, for one that is on at about midnight.
		at := time.Date(start.Year(), start.Month(), start.Day()+d, 0, r.Minute, 0, 0, loc)
		if off := start.Sub(at).Abs(); at.Weekday() == r.Weekday && off < repeatSlack {
			return at, off, true
		}
	}
	return time.Time{}, 0, false
}

// Showings returns what the repeat takes of its channel's programmes, by
// start, that begin at from or later and that it has not taken before: the
// one nearest to its time each week, or each episode of the series once.
// known is what RepeatEpisodes returns.
//
// The guide says which episode a programme is by a number, such as S1 E2,
// or by its subtitle. Of a programme with neither, each showing counts, and
// so it does with a subtitle that comes back on another day at the same time:
// "The latest headlines" is no episode.
func (r RecordingRepeat) Showings(ps []Programme, known map[string]time.Time, from time.Time, loc *time.Location) []Showing {
	taken := make(map[string]time.Time, len(known))
	for episode, start := range known {
		taken[episode] = start
	}
	vague := vagueSubtitles(ps, known, loc)
	var out []Showing
	weeks := map[string]int{} // where the showing of a week is in out
	for _, p := range ps {
		if p.Placeholder || p.Start.Before(from) || !r.Takes(p, loc) {
			continue
		}
		if r.Kind == RepeatWeekly {
			day, off, _ := r.week(p.Start, loc)
			episode := "on " + day.Format(time.DateOnly)
			if _, ok := taken[episode]; ok {
				continue
			}
			if i, ok := weeks[episode]; !ok {
				weeks[episode] = len(out)
				out = append(out, Showing{p, episode})
			} else if _, before, _ := r.week(out[i].Start, loc); off < before {
				out[i] = Showing{p, episode}
			}
			continue
		}
		showing, episode := "at "+p.Start.UTC().Format(time.RFC3339), episodeOf(p)
		if was, ok := taken[episode]; ok && (!vague[episode] || was.Equal(p.Start)) {
			continue
		}
		if _, ok := taken[showing]; ok {
			continue
		}
		if episode == "" || vague[episode] {
			episode = showing
		}
		taken[episode] = p.Start
		out = append(out, Showing{p, episode})
	}
	return out
}

// vagueSubtitles returns the names, as episodeOf has them, of the subtitles
// that tell no episode apart: those that come back on another day at the
// same time, among programmes and what was known of before.
func vagueSubtitles(ps []Programme, known map[string]time.Time, loc *time.Location) map[string]bool {
	starts := map[string][]time.Time{}
	for episode, start := range known {
		starts[episode] = append(starts[episode], start)
	}
	out := map[string]bool{}
	for _, p := range ps {
		episode := episodeOf(p)
		if !strings.HasPrefix(episode, subtitlePrefix) || out[episode] {
			continue
		}
		for _, was := range starts[episode] {
			out[episode] = out[episode] || anotherDay(was, p.Start, loc)
		}
		starts[episode] = append(starts[episode], p.Start)
	}
	return out
}

// anotherDay reports whether two times are on different days at the same
// time, or nearly.
func anotherDay(a, b time.Time, loc *time.Location) bool {
	const nearly = 10 // minutes
	a, b = a.In(loc), b.In(loc)
	apart := a.Hour()*60 + a.Minute() - b.Hour()*60 - b.Minute()
	if apart < 0 {
		apart = -apart
	}
	return a.Format(time.DateOnly) != b.Format(time.DateOnly) && min(apart, 24*60-apart) < nearly
}

// subtitlePrefix begins the name of an episode that its subtitle tells
// apart, which may be no episode's.
const subtitlePrefix = "name "

// episodeMark finds the season and the number of an episode, as guides
// write them into a title, a subtitle or a description: S1 E2, S01E02, S1,
// Ep. 2 or Season 1, Episode 2.
var episodeMark = regexp.MustCompile(`(?i)\b(?:s|season |series )(\d{1,4})[ .,:/-]*(?:e|ep|episode)[ .]*(\d{1,5})\b`)

// episodeOf returns the name of the episode that a programme is, or "" where
// the guide does not say.
func episodeOf(p Programme) string {
	for _, text := range []string{p.Title, p.SubTitle, p.Description} {
		if m := episodeMark.FindStringSubmatch(text); m != nil {
			return fmt.Sprintf("s%se%s", strings.TrimLeft(m[1], "0"), strings.TrimLeft(m[2], "0"))
		}
	}
	if name := plainName(p.SubTitle); name != "" {
		return subtitlePrefix + name
	}
	return ""
}

// asideMark finds what guides add to a title in brackets, or before it, that
// is no part of its show's name.
var asideMark = regexp.MustCompile(`(?i)[(\[](?:new|live|repeat|premiere|finale|hd|uhd|4k|n|r|l)[)\]]|^(?:new|live): `)

// showName returns the name of the show that a programme's title gives, to
// compare with others: without the number of its episode and what follows
// that, without marks such as (New) or a raised NEW, and without capitals,
// accents and punctuation.
func showName(title string) string {
	name := title
	if at := episodeMark.FindStringIndex(name); at != nil && plainName(name[:at[0]]) != "" {
		name = name[:at[0]]
	}
	name = asideMark.ReplaceAllString(strings.Map(func(r rune) rune {
		if isRaised(r) {
			return ' '
		}
		return r
	}, name), " ")
	if name = plainName(name); name != "" {
		return name
	}
	return Fold(strings.TrimSpace(title))
}

// isRaised reports whether r is one of the small raised letters with which
// guides mark a title, as new or live.
func isRaised(r rune) bool {
	return r >= 0x2B0 && r <= 0x2FF || r >= 0x1D2C && r <= 0x1D6A || r >= 0x1D9B && r <= 0x1DBF || r >= 0x2070 && r <= 0x209C || r == 0x2C7D
}

// plainName returns a name as names are compared: folded, with its letters
// and digits alone, and one space between words.
func plainName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			return r
		case r == '\'' || r == '’' || r == '‘':
			return -1
		}
		return ' '
	}, Fold(s))
	return strings.Join(strings.Fields(s), " ")
}
