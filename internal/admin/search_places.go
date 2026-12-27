// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"html/template"
	"strings"

	"overscan.gureet.ca/internal/store"
)

// searchPlace is a setting, or a page, that the search finds.
type searchPlace struct {
	Name  string // as its page calls it
	Text  string // where it is, or what it does
	Path  string // with the part of the page after a #
	Words string // what else it may be called
}

// searchIndex are the settings and the pages that the search finds. A test
// opens each and looks for its name and its part of the page.
var searchIndex = []searchPlace{
	{"One stream for boxes on the same channel", "Settings, Playback", "/admin/settings/playback#shared-tuner", "shared tuner sharing connection limit"},
	{"Pause live TV", "Settings, Playback", "/admin/settings/playback#timeshift", "timeshift rewind go back buffer"},
	{"Repair every channel", "Settings, Playback", "/admin/settings/playback#repair-all", "ffmpeg stutter freeze stuttering freezing buffering"},
	{"Repair HLS channels too", "Settings, Playback", "/admin/settings/playback#repair-hls", "m3u8 ffmpeg"},
	{"Change sound that a box cannot play", "Settings, Playback", "/admin/settings/playback#convert", "audio dts truehd dolby ac3 no sound silent"},
	{"Conversions at once, on the processor", "Settings, Converting", "/admin/settings/converting#transcode", "transcoding cpu transcode limit"},
	{"Live TV", "Settings, Converting", "/admin/settings/converting#live-transcode", "transcoding transcode convert quality smaller bit rate"},
	{"Films and series", "Settings, Converting", "/admin/settings/converting#films-transcode", "transcoding transcode convert quality smaller bit rate movies"},
	{"Profiles", "Settings, Converting", "/admin/settings/converting#profiles-title", "transcoding codec hevc h264 h265 bit rate size resolution"},
	{"Graphics card", "Settings, Converting", "/admin/settings/converting#graphics", "gpu nvidia intel amd vaapi nvenc quick sync hardware transcoding"},
	{"The PIN", "Settings, Parental lock", "/admin/settings/parental#pin", "parental password code lock children kids"},
	{"What a source marks for adults", "Settings, Parental lock", "/admin/settings/parental#adult", "adult xxx 18 hide lock"},
	{"Themes", "Settings, On the TV", "/admin/settings/tv#themes", "colours look skin appearance dark"},
	{"Themes of your own", "Settings, On the TV", "/admin/settings/tv#installed", "install upload colours"},
	{"Keep radio apart", "Settings, On the TV", "/admin/settings/tv#radio-apart", "radio stations music"},
	{"Your TMDB key", "Settings, Film details", "/admin/settings/details#tmdb-title", "posters plots ratings cast movie database api metadata"},
	{"Fill in a provider's missing posters", "Settings, Film details", "/admin/settings/details#tmdb-pictures", "tmdb pictures artwork covers"},
	{"This server", "Settings: its version, addresses and clock", "/admin/settings/server", "version update portal address url time zone uptime ffmpeg about"},
	{"Backups", "Settings", "/admin/settings/backups", "copy restore database save download schedule nightly weekly go back"},
	{"Password", "Settings, Your sign-in", "/admin/settings/sign-in#password", "change login account administrator"},
	{"Support bundle", "Settings, Help", "/admin/settings/help#support", "log logs report problem bug diagnostics"},
	{"Requests Overscan did not understand", "Settings, Help", "/admin/settings/help#requests", "capture unknown stalker"},
	{"Licence", "Settings, Help", "/admin/settings/help#licence", "license agpl source code"},
	{"Let recordings use", "Recordings: the room they may take", "/admin/recordings#recordings-cap", "disk space storage limit room gigabytes turn on"},
	{"When that is used", "Recordings: when they take all their room", "/admin/recordings#recordings-full", "delete old watched full disk space clean up automatic"},
	{"Recordings with no end", "Recordings", "/admin/recordings#end-title", "until stopped hours rec green key"},
	{"Record something", "Recordings", "/admin/recordings#record", "schedule timer series weekly"},
	{"TV guide", "Channels", "/admin/lineup/guide", "epg programmes schedule what is on"},
	{"Rules", "Channels: change many by their names, by themselves", "/admin/lineup/rules", "rename regex automatic"},
	{"Categories", "Channels: order, rename and number them", "/admin/lineup/groups", "find replace rename names order arrange numbers groups"},
	{"Find channels their guide", "Sources", "/admin/guides/channels", "epg match assign every channel no guide"},
	{"Find channels their logo", "Sources", "/admin/logos/channels", "picture icon picon match every channel"},
	{"Where a channel has no programme", "Sources, under Guides", "/admin/guides#empty-title", "placeholder empty guide epg fill"},
	{"Made here", "Channels: channels of your own films and series", "/admin/channels", "own channel loop pseudo"},
	{"Message the TVs", "People", "/admin/messages", "send notice text"},
	{"TV apps", "People: which kinds are let in", "/admin/accounts/outputs", "xtream m3u stalker links outputs login api"},
	{"Turned away", "People: devices that may not join", "/admin/devices/away", "blocked block unblock refused"},
	{"Add a device", "People", "/admin/devices/new", "mag box new pair phone app"},
	{"Add a person", "People", "/admin/accounts/new", "account user new household family"},
	{"Add a source", "Sources", "/admin/sources/new", "provider xtream m3u stalker portal folder jellyfin new"},
	{"Add a guide", "Sources", "/admin/guides/new", "xmltv epg new"},
	{"Add logos", "Sources", "/admin/logos/new", "pack picons icons new"},
	{"New playlist", "Channels", "/admin/lineups/new", "add lineup custom categories"},
}

// searchPlaces finds the settings and pages whose names, and what else they
// are called, have a word that begins with each word of a search.
func searchPlaces(query string) []searchHit {
	words := strings.Fields(strings.Map(wordBreak, store.Fold(query)))
	var out []searchHit
	for _, p := range searchIndex {
		text := " " + strings.Map(wordBreak, store.Fold(p.Name+" "+p.Text+" "+p.Words))
		all := len(words) > 0
		for _, word := range words {
			all = all && strings.Contains(text, " "+word)
		}
		if all {
			out = append(out, searchHit{Name: p.Name, Text: p.Text, URL: template.URL(p.Path), rank: rankOf(p.Name, query)})
		}
	}
	return out
}
