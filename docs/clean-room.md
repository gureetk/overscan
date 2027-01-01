# Clean-room policy

Overscan implements a protocol that Infomir's proprietary middleware also implements. It also reads the Xtream API, which proprietary IPTV panels serve, and will serve that API itself from M6. This page says how we document and build these protocols so that Overscan stays an independent work. It is a project policy, not legal advice; a short consultation with a lawyer before a public release is sensible.

## Principle

Behaviour can be documented from what is public or observable. Proprietary code cannot be copied, translated or paraphrased. When in doubt, leave it out and ask.

## Allowed sources

- Infomir's public documentation: the wiki, the JavaScript API reference, the public REST reference and published example portals, under their own terms.
- Community documentation and forum posts, as descriptions of behaviour. Check the licence before copying any text or code from them.
- Open-source clients and servers, under their licences, with their licence conditions respected. The maintainer's own client code is a source too.
- Traffic from your own devices talking to your own Overscan server, and from your own devices talking to portals you are entitled to use. Capture only what you need, and redact MAC addresses, serial numbers, tokens and credentials before sharing anything.
- Observation of how a real box behaves with your own server, including what its web UI asks for.

## Not allowed

- Leaked, stolen or otherwise unauthorised copies of proprietary server code, firmware sources or documentation.
- The source of Infomir's old Stalker Middleware. Copies survive in forks of a GitHub repository whose original now holds only a README. Some describe the code as open source, but it carries no licence, so it counts as proprietary here.
- Code, configuration or data extracted from firmware images, or from a portal install you are not licensed to inspect, and anything derived from them.
- Leaked, decoded or otherwise unauthorised copies of IPTV panel code (Xtream Codes, XUI and the like), and anything derived from them. That includes write-ups made by reading such code: some "API documentation" online says it was produced by analysing decoded panel source.
- Decompiling, disassembling or otherwise reverse engineering Infomir software where the licence forbids it.
- Copying the look, text or assets of Infomir's portal skins, or any Infomir mark or artwork.
- Real portal addresses, accounts, MAC addresses or content in the repository, including in tests and fixtures. Fixtures are fictional.

## Provenance

Every protocol behaviour that Overscan implements or documents should say where it came from, in one of three levels:

| Level | Meaning |
| --- | --- |
| **Documented** | Written down in a public source, which the note names. |
| **Observed** | Seen in traffic from a device or client the contributor owns. Say which model and firmware, or which client and version. |
| **Assumed** | Inferred, or taken from a client written against an unverified description. Treat as a hypothesis and mark it as such. |

The notes in [protocol/stalker-protocol-notes.md](protocol/stalker-protocol-notes.md) start out at the **Assumed** level: they were derived from a client implementation written by the maintainer and from community documentation, and that client has only been tested against fakes. Entries move to **Observed** when a real box or client confirms them, and the notes are corrected where the real thing disagrees.

When a portal's film needs no link (D203) is **Assumed**, from how two open-source clients behave: the Kodi add-on [plugin.video.stalkervod](https://github.com/rickeylohia/plugin.video.stalkervod) (GPL-3.0), for channels, and [IPTVnator](https://github.com/4gray/iptvnator) (MIT), for films. None of their code is copied. IPTVnator's own documentation says that it follows the behaviour of the portal's web page; that page's code was not read.

The notes in [protocol/xtream-api-notes.md](protocol/xtream-api-notes.md) start at the **Documented** and **Assumed** levels: they come from open-source clients and servers and from public write-ups, each named. Entries move to **Observed** when Overscan meets a real panel, which the note describes in general terms, without naming the provider.

The notes in [protocol/jellyfin-api-notes.md](protocol/jellyfin-api-notes.md) are **Documented** from Jellyfin's own source code, which is open source (GPL-2.0): they describe its behaviour in our words and copy none of its code.

The notes in [protocol/plex-api-notes.md](protocol/plex-api-notes.md) are **Documented** from Plex's own API documentation and from an OpenAPI description of that API published under the MIT licence. Plex Media Server is not open source, and none of its code is read.

The notes in [protocol/catchup-notes.md](protocol/catchup-notes.md) are **Documented** from the public documentation of two players that read catch-up from playlists, one of them open source, whose code was not read, and from a streaming server's own documentation; Overscan's choices where they leave room are marked as such.

The notes in [protocol/playlist-notes.md](protocol/playlist-notes.md) are **Documented** from the public documentation of the same two players, and not from their code.

The notes in [protocol/m3u-output-notes.md](protocol/m3u-output-notes.md), on the playlists and guides that Overscan serves to players, are **Documented** from the same players' public documentation and the XMLTV project's description of its format, and mark Overscan's own choices as such; no player's code is read.

Section 10 of [protocol/xtream-api-notes.md](protocol/xtream-api-notes.md), on what Overscan serves to players that sign in with a login, is written from the sections before it and their public sources, and marks Overscan's own choices as such. The Xtream output is written from those notes alone: no panel's code, decoded or not, and no player's code is read. What players send to a contributor's own server may add **Observed** entries later, described in general terms.

The notes in [protocol/tmdb-notes.md](protocol/tmdb-notes.md) are **Documented** from The Movie Database's own developer documentation, the documentation of an open-source client (MIT), whose code was not read, and answers on TMDB's forum. The TMDB ID that an Xtream server gives a film (D143) comes from the published types of the open-source Xtream client that [protocol/xtream-api-notes.md](protocol/xtream-api-notes.md) already cites, read from its npm package; which pictures want replacing, and how a provider's title's name is cleaned before it is looked up, are Overscan's own.

Guides of the household's own (D139) are read as sources' guides are, from the XMLTV project's description of its format, [`xmltv.dtd`](https://github.com/XMLTV/xmltv/blob/master/xmltv.dtd), which also gives a channel's icon. How their channels are matched with the sources' channels is Overscan's own, by guide ID and by name; no other project's matcher, and no guide manager's code, is read. The country tags it reads are ISO 3166-1's two-letter codes, a public standard. The suggestions for a channel's guide chosen by hand (D140) are Overscan's own too: words weighed by how few names have them, and Levenshtein's edit distance, a textbook algorithm, for words spelt a little differently. Moving a source's channels to other sources (D144) matches them in the same way, by guide ID and by name.

Logo packs (D184) are matched with channels by rules of Overscan's own, from the pictures' names. That such names end in a country's two letters, or lie in a folder named after the country, comes from the public README and the file names of [tv-logo/tv-logos](https://github.com/tv-logo/tv-logos), a collection of channels' logos; that a guide ID ends in a country's two letters, from the public list of channels of [iptv-org/database](https://github.com/iptv-org/database) (Unlicense). The names of countries and their two-letter codes are ISO 3166-1's. The ZIP format is read by Go's own library. No other project's matcher is read, and no logo, no pack and no list of either project is in this repository.

Transcoding (D73, D110, D146, D206) is written from public documentation only:
- ffmpeg's own manual: its codecs, with the VA-API encoders and their rate controls and low-power mode, its filters, and its options;
- the FFmpeg wiki's pages on hardware acceleration and on VA-API;
- the README of Intel's media driver for VA-API (MIT), for which codecs Intel graphics decode and encode, in which of its builds, and what bit-rate control in low-power encoding needs;
- Debian's packages and their descriptions, for which packages hold the drivers;
- the systemd.exec manual page, for the unit's sandbox and its devices;
- Proxmox VE's manual of `pct.conf`, for passing a device to a container.
- x265's documentation of its options, for the HDR10 metadata of the clip with which the test at start tries tone mapping on the graphics (D148), and for its profiles and tiers (D206);
- the standards for H.264 and HEVC (ITU-T H.264 and H.265), for what each level and tier allows of a picture's size, rate and buffer (D206). What libx264, libx265 and ffmpeg mark a stream with was found by running them on made-up pictures.
- the HTTP standard, RFC 9110, for the range requests in which players seek in a transcode at a constant rate, and ffmpeg's manual of its MPEG-TS muxer, for that rate (D151).

Other sources, such as Mesa's documentation for AMD graphics, are added here before they are used. No other project's transcoding code is read: no media server's, stream proxy's or transcoding tool's. How Overscan chooses what to transcode, its profiles and their mapping to ffmpeg's options are its own.

HLS output (D153) is written from public specifications and documentation only:
- RFC 8216, *HTTP Live Streaming*, for playlists, segments, and what a server and a player do with a live playlist;
- its revision in progress at the IETF, draft-pantos-hls-rfc8216bis, where it changes those rules;
- Apple's public *HLS Authoring Specification for Apple Devices*, for the segments and playlists that players expect;
- ffmpeg's manual of its `hls` and `segment` muxers and of its HLS demuxer, which tests use to play Overscan's HLS as a player would;
- the standards for MPEG-TS, H.264 and HEVC (ITU-T H.222.0, H.264 and H.265), for the PAT and the PMT and for finding keyframes.

No other project's HLS or segmenter code is read: no media server's, stream proxy's, tuner manager's or playlist manager's. How Overscan cuts a stream into segments and serves them is its own.

Channels of the household's own (D157) are written from public documentation only:
- ffmpeg's manual, for reading a file from a time, for its filters, for its image demuxer, which makes the card's pictures, and for its MPEG-TS muxer;
- the standard for MPEG-TS (ITU-T H.222.0), for a stream's clock and counters where one file's stream joins the next;
- the user guide of ErsatzTV, an open-source project that makes such channels (zlib licence), for what such channels offer their users: lists, orders, programmes at set times, and filler. None of its code is read.

Other sources are added here before they are used. No other project's code for laying out schedules, or for playing files out as a channel, is read: no media server's and no channel maker's. How Overscan lays out a schedule, joins files into one stream and fills its gaps is its own.

Which addresses a source that is kept to public addresses may not reach (D121) comes from IANA's registries of IPv4 and IPv6 special-purpose addresses and the RFCs that they list, which are public standards data. No other project's code for such a check is read.

The matrix in [compatibility.md](compatibility.md) says how to connect each app from its public documentation, and what each did from tests with the app, which are **Observed**. No app's code is read.

## Contributor rules

- Do not paste proprietary code, or text from it, into issues, pull requests, comments or commit messages, even to ask a question.
- If you have read proprietary Infomir server code or have had access to firmware sources, say so before contributing, and stay off the Stalker protocol modules and notes. If you have read proprietary IPTV panel code, say so too, and stay off the Xtream adapter, the Xtream output and their notes. You can still help with everything else, such as the other source adapters, the admin UI and packaging.
- Describe behaviour in your own words, and add the provenance level and source to what you write.
- Captures contributed as evidence must be redacted and must come from your own devices.
- Sign off every commit (`Signed-off-by`) to certify the Developer Certificate of Origin. That includes the statement that you have the right to submit the work under the project's licence.

## Trademarks

"Stalker", "Ministra", "MAG" and "Infomir" belong to their owners, as do the names of IPTV panels such as Xtream Codes. Overscan uses them only to say what it is compatible with. They are not part of Overscan's name, logo or interface, and the interface does not imitate Infomir's design. Overscan is not affiliated with or endorsed by Infomir, or by the makers of any IPTV panel.

## If a problem is found

If something in the repository looks like proprietary code or data, open a private report rather than a public issue. We will remove it, rewrite the affected part from allowed sources and record what happened in [decisions.md](decisions.md).
