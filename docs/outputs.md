# Players other than the boxes

Overscan can serve the household's channels, films and series to players other than the MAG boxes and Stalker clients, in two ways:

- **A playlist and a guide**, for players that read an M3U playlist and an XMLTV guide, such as Kodi's IPTV Simple Client, VLC or TiviMate. Their addresses carry a token of the account's (D103).
- **An Xtream login**, for players that sign in to an Xtream server with a username and a password, such as TiviMate or OTT Navigator. They get the channels, with their guide and past programmes, and the films and series too (D104).

The admin calls such players *TV apps*, and an account a person: each has a page in *People* ([D190](decisions.md)). A person's player signs in as their account, sees that account's lineup, and plays through Overscan within the account's and each source's limits (D102). The outputs are off until you turn them on, and so is each account's own switch: a household that turns on nothing sees nothing change.

What a player reads is described in [`protocol/m3u-output-notes.md`](protocol/m3u-output-notes.md) and in section 10 of [`protocol/xtream-api-notes.md`](protocol/xtream-api-notes.md). Which players have been tried, and what they did, goes in [`compatibility.md`](compatibility.md).

## Turning on a playlist and a guide

1. Admin → *Add* → *A device* → *A TV app*, and choose whose it is. The same is on the person's page in *People*, under *For a TV app*.
2. If it says that TV apps are off for everyone, *Let TV apps in*.
3. *Make links*. The page shows two addresses, each with a button to copy it: the playlist's, `http://<server>:8080/playlist/<token>.m3u`, and the guide's, `http://<server>:8080/epg/<token>.xml.gz`.
4. Give the player the playlist's address. Most players read the guide's address from the playlist; others take it on its own too.

## Turning on an Xtream login

1. Admin → *Add* → *A device* → *A TV app*, choose whose it is, and *Let TV apps in* if they are off, as above.
2. The page offers a user name and a password that it made up. Keep them or type others: a password has 8 to 128 letters without accents, digits, `.`, `_`, `-` or `~`, and is not the admin's or a source's.
3. *Make a login*. The page shows the server's address, `http://<server>:8080`, the user name and the password, each with a button to copy it. Copy the password then: Overscan keeps only its hash, and does not show it again.
4. In the player, add an Xtream (or *Xtream Codes*) playlist with that address, the username and the password.

A player that reads only playlists can use the login too: `http://<server>:8080/get.php?username=<username>&password=<password>` is the account's playlist, and `http://<server>:8080/xmltv.php?username=<username>&password=<password>` its guide.

A person who should have a lineup of their own, a limit of their own or their own end date gets an account of their own, from *Add* → *A person*.

The person's page says when the login and the links were last used, as *TV apps* in *People* does for everyone, so that one that nobody uses can be turned off. Uses are noted ten minutes apart.

## What the player gets

- The channels that the account's lineup shows, in its order, with their numbers, groups and logos. Locked channels are left out once the account has a parental PIN, since a player cannot ask for it.
- Radio stations, marked as such.
- Past programmes of channels whose source keeps an archive, for players that play catch-up from a playlist.
- A guide of those channels, from a day back, or as far back as a channel's archive, to a week ahead, with every time in UTC. Where *Sources* → *Every channel*, under *Guides*, asks for placeholder programmes, a channel has a programme named after it in each block of time over the next two days in which it has none (D142). An account's players read two guides at a time, and another waits until one of them is done (D172).
- With an Xtream login, the films and series too, as the boxes' *Movies* and *Series* show them. A Stalker portal gives its films and series 14 at a time, so of one a player gets only the categories that you pick for TV apps on the portal's page ([guide.md](guide.md)): Overscan reads those in the background, and the player gets what it has read so far. Most players keep a list for a day or more, so have yours read it again once the source's page says that everything was read. A film's or a series' details are read from its source when a player opens it, as when a box does.

An account that uses only some sources, as *Sources* on the person's page says, gets only what comes from them: the channels with a stream of theirs, their own or a backup's, playing from those streams alone, and the films and series of those sources. Channels of the household's own come from the source *overscan*, and play only where the account uses the sources of what they play too ([channels.md](channels.md)). Recordings play from the `recordings` folder source, so such an account plays them only if that source is among its own.

Each channel plays through Overscan as one continuous MPEG-TS stream, never from the source's own address, which keeps its login on the server. With an Xtream login, a player that asks for HLS gets it for channels whose source sends HLS. Films and episodes play as their files are, and the player can seek in them.

## HLS for players

Some players play live TV better as HLS, a playlist of short segments that the player fetches one after another, than as one long stream. Turn on *HLS* under *For a TV app* on the person's page (off at first), and their players can ask for its live channels as HLS (D153):

- with its Xtream login, at a channel's `.m3u8` address, `/live/<username>/<password>/<id>.m3u8`, which the login now offers beside `.ts`, or from `get.php` with `output=m3u8`;
- with its playlist, from the playlist's address with `?output=m3u8` added, `/playlist/<token>.m3u?output=m3u8`, whose channels then have `.m3u8` addresses.

The playlist without `output=m3u8`, and every `.ts` address, play as before. Boxes and Stalker apps always get one stream. With *HLS* on, a playlist address with no ending, `/playlist/<token>/<id>`, is taken for the `.ts` one: ask for `.m3u8` to get HLS. With it off, such an address is not found.

Overscan cuts the HLS itself from the channel's one stream, at its keyframes, without transcoding it: segments of about 4 seconds, kept in a buffer on the server's disk, and a playlist of the newest six or so, so a player starts about 12 seconds behind live. The first player of a channel waits a few seconds for its first two segments. **All the HLS players of a channel share one connection to its source**, as the shared tuner's screens do, even while *One stream for boxes on the same channel*, on *Settings* → *Playback*, is off: turn the switch on only if your provider allows that. A player's HLS counts as one stream against the account's limit, and ends 30 seconds after the player stops asking for it.

A channel that Overscan transcodes for the player, because the channel, its group or live TV says *always*, or the account's *Live channels* profile, is HLS of the transcode. The channel's HLS players that get the same profile share one transcode, which counts once against the number at a time, and their segments are 4 seconds long. When no transcode can start, they get the channel's HLS as its source sends it, as one-stream players get the stream as sent.

A channel of the household's own ([channels.md](channels.md)) is HLS of its one transcode, which its boxes and its other players share too; its account's *Live channels* profile does not change it.

Radio stations play as one stream at their `.m3u8` addresses, and channels whose source sends HLS play that HLS, as before. *Home* says so of a player's HLS, and how fast its transcode goes, among the stream's details.

A player that cannot play what a source sends, or a network too slow for it, can get live channels transcoded with a profile: one of Overscan's own, such as *h264-720p* or *hevc-1080p*, or one of the household's own made on *Settings* → *Converting*. Choose it at *Live channels* on the person's page, and set *Conversions at once, on the processor* there to one or more, whose number at a time each such stream counts against, or give Overscan the server's graphics, which have a number of their own. Live TV, a group or a channel can also be set to be transcoded always, or never, for every player ([transcoding.md](transcoding.md)). Transcoding in software takes a strong processor; without it, or when the number at a time is reached, channels play as their sources send them. Players get films and series as their sources send them, but for those that *Settings* → *Converting* → *Films and series*, a shelf or a title sets to be transcoded always: those come transcoded with the profile, at a constant rate, and players can seek in them as in a file ([transcoding.md](transcoding.md)).

## Limits

- **The account's limit.** *Streams* on the person's page caps what its boxes, Stalker clients and players play together. A player that changes channel stops its own stream first; another player of the account is refused while the account is at its limit. Overscan tells players apart by their address and their user agent, so two players on one address with the same user agent count as one.
- **Each source's limit** holds as it does for the boxes: a source never plays more streams than it allows.

## Keep it on your network

The playlist's addresses need no password: whoever has them can play the account's channels. Treat them as a password, and make new ones from the person's page (*Make new links*) if they leak: the old ones stop working at once, and so does what players play with them. An Xtream player sends the account's password in every address it asks for, so give the login a password of its own, and change it if it leaks: what players play with the old one stops too.

Turning off TV apps, a person's links (*Links work*) or their login (*Can sign in*) stops what their players play at once, and so does the account's end (D105). Turning off *HLS* stops their HLS alone. A player whose HLS was stopped cannot start it again from the addresses that it holds; it has to ask the output again, which checks its token or login.

By default the outputs answer only players on the server's own networks: private addresses, the server itself, and VPNs that use the shared address space, such as Tailscale's. To reach them away from home, use a VPN into the home network rather than an open port (D128); a reverse proxy with TLS that you trust is the other way, outside what Overscan is made for. *From anywhere*, in *People* → *TV apps*, lifts the check, and should be on only behind one of those. Name such a proxy in `trusted_proxies` in the configuration file (D119): the check then looks at the player that the proxy names in its `X-Forwarded-For` header, and refuses a request that names no one, and wrong logins count against that player alone. A proxy that is not named there seems to be every player: the check lets every player through, so the proxy has to decide who reaches the outputs, and wrong logins through it make every player's logins wait for a while, since they count by address.

Wrong logins slow down as the admin's sign-in does: after five from one address within 15 minutes, that address's logins wait until the first of them is 15 minutes old, and after 50 from anywhere, everyone's do. What plays goes on, and players that use a playlist's addresses are not affected. [`security.md`](security.md) says what else Overscan does to keep the outputs safe.
