# Overscan: project plan

**Status:** draft 2, 11 November 2026 (draft 1: 10 November 2026). Draft 2's proposals were accepted on 11 November 2026 and are recorded in [`decisions.md`](decisions.md) as D17 to D29; the probe results from the MAG322w1 added D32 and D33. M2's first decisions, D44 to D49, were taken on 13 November 2026.
**One line:** a free, self-hosted portal server that takes any source (Xtream, Stalker, M3U, Jellyfin, Plex, local files) and serves it to set-top boxes and players: a native UI for MAG boxes and a Stalker-compatible API first, then M3U/XMLTV, Xtream and HDHomeRun outputs, so one server can feed every player in the house.
**First target:** an Infomir MAG322w1, running Overscan in a Proxmox LXC.
**Companion docs:** [`protocol/stalker-protocol-notes.md`](protocol/stalker-protocol-notes.md) (what a Stalker client expects), [`clean-room.md`](clean-room.md) (how the protocol is documented), [`decisions.md`](decisions.md) (decision log).

---

## 1. What Overscan is

Operators of IPTV services run proprietary middleware to give set-top boxes a portal: a channel list, a guide, movies, series, favorites, catch-up. Home users who own those boxes (MAG boxes especially) cannot get that middleware, and most of the free tools around it are clients or proxies, not servers.

Overscan is the server. It ingests content from the sources people already have, merges it into one catalog, and publishes it through the protocols boxes and apps speak. A MAG box points at Overscan and sees a normal portal with the user's own channels, movies and series. Later, the same catalog feeds every other player in the house (section 21).

### Goals

| # | Goal |
|---|---|
| G1 | Serve MAG boxes (MAG322w1 first) with a native portal UI that works on their old browser, and MAG emulators such as StbEmu with the same page. |
| G2 | Serve Stalker-compatible clients through the Stalker API (the reference client first, defined in the glossary; OTT Navigator and TiviMate as compatibility targets). |
| G3 | Ingest from M3U/XMLTV, Xtream, upstream Stalker portals, Jellyfin, Plex and local files into one catalog. |
| G4 | Convert between protocols: Xtream to Stalker, Stalker to Xtream or M3U, M3U to Stalker, libraries to everything. Stalker output comes first; the other outputs arrive in the hub stage (M6). |
| G5 | Household features: devices, profiles, favorites, parental PIN, resume points, messages. |
| G6 | Easy to run: one binary, SQLite, a web admin, a documented LXC and Docker setup. |
| G7 | Clean-room, openly licensed, and documented well enough for others to contribute. |
| G8 | Later, act as the household's IPTV hub: every player in the house gets a curated lineup through the protocol it speaks, with per-person logins and rule-based customization (section 21). |

### Non-goals (v1)

- Reseller, billing and multi-tenant operator features. They are a large scope and are the part of Ministra most tied to commercial operations. They stay out in the hub stage too: the Xtream-compatible output is for the server's own users, not for running a panel.
- DRM, conditional access or anything that circumvents provider restrictions.
- Hosting, supplying or recommending content. Users bring their own lawful sources.
- Replacing Infomir's firmware or building custom firmware images.
- Native mobile apps. Existing players and the reference client are the clients.

### Principles

1. **Household first.** A home with a handful of devices, not a service with thousands of subscribers.
2. **The server owns the truth.** Upstream URLs and credentials never reach a client. Clients get short-lived links minted by Overscan, and streams are proxied unless a source is marked as safe to redirect.
3. **Resolve at play time.** Links expire upstream, so Overscan asks for them when someone presses play.
4. **Be lenient in, strict out.** Parse messy upstream data defensively and emit clean, predictable answers.
5. **Prefer not transcoding.** Redirect, proxy or remux first; transcode only when a device cannot play the source, or where the household says to transcode always (D146).
6. **Light enough for an LXC.** Budgets for RAM and CPU are part of the design (section 15).
7. **Clean room.** See section 17.
8. **Interoperate, and grow where households need it.** Overscan reads the M3U, XMLTV and Xtream output of other tools, so a household can keep one it likes, or manage its sources in Overscan alone (D133) and make channels from its own libraries there (D157). Jobs outside a household's needs stay with tools made for them.

---

## 2. Scenarios

| # | Scenario | What it needs |
|---|---|---|
| S1 | Repurpose a MAG322w1 as a front-end for Jellyfin, Plex and local files. | Library adapters, MAG UI, remux/transcode, resume. |
| S2 | Use an Xtream subscription on a box that only speaks Stalker. | Xtream adapter, Stalker API server, device registry. |
| S3 | Merge several playlists and accounts into one lineup with one guide. | Lineup layer, EPG matching, M3U and Stalker adapters. |
| S4 | Give every device at home its own favorites, PIN and resume points. | Profiles, per-device state. |
| S5 | Feed the reference client (or another app) from the same server. | Stalker API conformance. |
| S6 | Give every player in the house (TiviMate, Kodi, VLC, Plex or Jellyfin Live TV) the same curated lineup, each person with their own login. | Accounts, M3U/XMLTV and Xtream output, lineup rules (the hub stage, M6). |
| S7 | Manage several providers in Overscan alone, without a playlist manager in front of it. | Choosing what each source brings, lineups of the household's own groups, guides of their own, pictures where sources leave gaps (M8, M9). |
| S8 | Make channels of the household's own films and series, which play around the clock with a guide on every screen. | Lists and orders, a schedule on a clock, one transcode for each channel that is watched, guide programmes made from the schedule (M12). |

**Order.** Live TV (S2, S3) comes before libraries (S1) because it needs no transcoding and exercises the whole path from source to box. If S1 matters more, M2 and M3 can swap; nothing in the architecture depends on the order.

**Terms of service.** Users are responsible for using their subscriptions as the provider allows. Overscan always enforces each source's own connection limit and never exceeds it. Sharing one upstream stream between several local viewers ("shared tuner" mode) is off by default and documented as the user's call. Outputs count too: every stream an Overscan output serves counts against its source's limit.

---

## 3. Compatibility surfaces

| Surface | Consumers | Contract | Priority | From |
|---|---|---|---|---|
| MAG portal UI (served at `/c/`) and its device API | MAG322w1; MAG emulators such as StbEmu | Our own design; the device API is documented in `docs/api/device.md` | P0 | M1 |
| Stalker API (`/portal.php`, `/stalker_portal/server/load.php`) | The reference client and Stalker clients with their own UI (OTT Navigator, TiviMate) | `stalker-protocol-notes.md` and the conformance suite | P0 | M1 |
| Admin web UI and REST API | The administrator | OpenAPI document | P0 | M2 |
| M3U + XMLTV output | Any player; Plex and Jellyfin Live TV | Standard formats | P1 | M6 (an admin-only debug playlist in M1) |
| Xtream-compatible output (`player_api.php`, `xmltv.php`, stream paths) | Xtream players | Community documentation, to be written up under `docs/protocol/` | P1 | M6 |
| HDHomeRun emulation | Plex, Jellyfin and Emby Live TV | Community documentation of the HTTP endpoints | P2 | Backlog |
| Ministra-style management REST (accounts, tariffs, events) | Scripts and glue | Infomir's public REST docs | P3, optional | Backlog |

The MAG itself only loads a web page, so for MAG-native support we write both ends of that conversation. The Stalker API matters most for third-party clients, which expect Ministra-style answers exactly.

MAG emulators are a different case. StbEmu loads the portal's own web page and emulates the box's JavaScript API (it can emulate a MAG322), so it exercises our MAG UI, not the Stalker JSON API ([StbEmu docs](https://docs.stbemu.com/)). Clients with their own UI, such as OTT Navigator and TiviMate, call the Stalker API directly.

---

## 4. Architecture

```
        sources                       Overscan                    devices and players
  ┌──────────────────┐   ┌────────────────────────────────┐   ┌──────────────────────────┐
  │ M3U + XMLTV      │   │ adapters ─► catalog ─► lineup  │   │ MAG322w1 (our web UI)    │
  │ Xtream           │──►│ EPG engine (UTC inside)        │──►│ Stalker clients          │
  │ upstream Stalker │   │ accounts, devices, profiles,   │   │ Xtream players (M6)      │
  │ Jellyfin / Plex  │   │   parental controls            │   │ M3U/XMLTV players (M6)   │
  │ local files      │   │ portals: device API, Stalker,  │   │ Plex/Jellyfin Live TV    │
  └──────────────────┘   │   M3U/XMLTV, Xtream, HDHomeRun │   │   via HDHomeRun (M6)     │
           ▲             │ stream hub: links, sessions,   │   └──────────────────────────┘
           └─────────────┤   limits, proxy, failover ─────┼──► ffmpeg (remux, transcode)
                         │ admin UI + REST API + jobs     │
                         └────────────────────────────────┘
```

### Components

- **Source adapters.** One per source type behind a common interface: validate, refresh catalog, resolve a playable stream at play time. They never talk to devices. Each declares what it mirrors and what it fetches on demand, whether its URLs carry secrets, and its connection and request limits.
- **Catalog.** Normalized channels, programmes, movies, series, seasons, episodes, media files and categories, stored in SQLite. Every item keeps its source and source id.
- **Lineup.** An editorial layer over the catalog: renumber, rename, regroup, hide, merge duplicates, map to guide data. Devices see the lineup, not raw source data, and the lineup also says what an account may see (D45). Edits survive refreshes from M2 (D47); in the hub stage they become rules, and a household can keep several lineups (section 21).
- **EPG engine.** Imports XMLTV, portal guides, Xtream and Jellyfin guides, matches them to channels, stores everything in UTC, and answers by the requesting device's time zone. It imports only channels that a lineup uses, and prunes past days beyond the longest catch-up window.
- **Stream hub.** Mints signed links, opens and tracks sessions, enforces per-source (and later per-account) connection limits, proxies by default, remuxes or transcodes when a device needs it, and runs ffmpeg. In the hub stage it also fails over between alternative streams.
- **Portals.** The device API for our MAG UI, the Stalker API for third-party clients, and in the hub stage M3U/XMLTV, Xtream and HDHomeRun outputs. All of them call the same services.
- **Accounts, devices and policy.** Accounts (a household starts with one), devices by MAC with an approval flow, profiles, parental rules, expiry, messages.
- **Artwork.** Fetches logos and posters, resizes them to the size a screen asks for, converts them to formats the box can show, and caches them on disk.
- **Jobs.** Source refreshes, EPG imports, library scans, cleanup, later recordings.
- **Admin.** Web UI and REST API over the same services.

### Key design decisions

1. **Stable internal ids.** Each item has an internal id that survives refreshes. Per-protocol ids (Stalker ids, Xtream ids) map to it, so clients' favorites do not break when a source refreshes. Identity across refreshes comes from a per-adapter key: provider ids for Xtream and Stalker, item ids for Jellyfin and Plex, paths for local files, and for M3U the `tvg-id`, else a normalized name and group. Items that disappear are kept as tombstones for a grace period, so a channel that comes back keeps its id and its place in favorites.
2. **UTC inside, device time zone outside.** Stalker guide days follow the `timezone` cookie.
3. **A capability profile per device.** Describes which codecs, containers, subtitle types and bitrates a device plays. The hub uses it to choose redirect, remux or transcode.
4. **Unknown requests are logged, not just rejected.** Every unimplemented Stalker action is recorded with its parameters, giving us a capture of what real boxes and clients ask for.
5. **Two device-facing APIs over one set of services.** The MAG UI talks to a small device API made for it: few round-trips, data shaped for each screen, artwork at the right size, numbers as numbers. The Stalker API is a compatibility surface with Ministra's quirks (pages of 14, numbers as strings, `cmd` strings). Both call the same services, so their behavior cannot drift, and the UI is free to need things Stalker never modelled (profiles, resume, search across everything).
6. **Accounts hold entitlements; devices belong to accounts.** Stalker clients are identified by MAC, but M3U and Xtream players log in with credentials. With accounts in the first schema (one household account by default), the hub stage adds logins, not a data migration.
7. **Mirror what is cheap, fetch the rest on demand.** Live channels, categories and guides are mirrored on refresh. Large movie catalogs, series details and anything a portal pages 14 items at a time are fetched when someone browses them and cached for a while. A refresh must never look like a crawl to a provider. One switch goes further, off at first and for the administrator to turn on for an Xtream server: the lookup of missing posters, one title at a time (D183). And the administrator can pick categories of a Stalker portal's films and series to be read in the background, a page every 5 seconds, since a player takes whole lists at once; none is picked at first (D204).
8. **Proxy by default.** Most provider URLs embed credentials or tokens, so redirecting would hand them to the device. Proxying also makes session counting exact, which connection limits depend on. Redirect is an opt-in for sources whose URLs carry no secrets.

---

## 5. Data model (first draft)

| Table | Key columns and notes |
|---|---|
| `sources` | id, type, name, host (shown in the admin), enabled, max connections, request limits, redirect allowed, refresh schedule, new categories hidden, short name (D186), last status |
| `source_secrets` | source id, the address and credentials, encrypted (D46) |
| `categories` | id, source id, kind (live, movie, series, radio), name, adult flag |
| `source_categories` | source id, kind (live, movie, series), the source's key, name, items at the last read, ticked; and `source_category_choices`, whether a source brings only the ticked categories of a kind (D135) |
| `channels` | id, source id, source ref (for M3U, the stream address, encrypted: D46), identity key, name, number, logo, category, xmltv id, archive days, adult, missing since, repair, what is transcoded of it (D57, D147) |
| `lineups` | id, name, whether it holds only what its groups take, and what its groups without their own do with names and failover (D106, D136, D186) |
| `lineup_groups` | id, lineup id, name, hidden, first number, what is transcoded of its channels, what happens to their names and which are the same; the categories it holds, from any source (D47, D137, D147, D186) |
| `transcode_profiles` | the profiles that the administrator makes: name, codec, largest size, quality, highest bit rate, frame rate, deinterlacing, HDR made SDR, 10 bits, sound (D147, D206) |
| `lineup_entries` | id, lineup id, number, whether the administrator pinned it, the group whose first number gave its number, display name, group, logo override, hidden or shown, EPG override (D47, D137) |
| `channel_health` | channel id, when its stream last failed to start and how many times in a row, when one last started, whether it is hidden until it plays again, and what its stream held when last read: video codec, size, scanning, bit depth, frame rate, dynamic range, audio codecs (D138) |
| `lineup_entry_streams` | lineup entry id, channel id, priority (one row per entry until merged channels arrive in M6) |
| `rules` | lineup id, position, match, action, enabled (M6) |
| `programmes` | channel id, start, end (UTC), title, description, category, archive flag |
| `guides` | guides of the household's own: name, address (encrypted) and host, user agent, public addresses only, enabled, order, and their last read (D139) |
| `guide_channels`, `guide_programmes` | the channels that each guide lists, with their names and icon, and the programmes of those of them that fill a channel, a generation at a time; and `channel_guide_matches`, which guide's channel fills each channel without programmes of its own (D139), or that was chosen for it by hand (D140) |
| `channel_guide_choices` | a channel's guide chosen by hand: a guide's channel, another channel's guide, or none (D140) |
| `logo_checks` | whether a logo's address loads, as the background check last found it (D141) |
| `logo_packs`, `logo_pack_countries` | the logo packs: name, file, order, enabled, and what the file holds; and the countries that their pictures name, those ticked, and how many more channels each would fit (D184) |
| `channel_logo_matches` | which picture of which pack each channel takes, and whether by guide ID, by name and country, or by name alone (D184); a picture chosen by hand is a logo override in `lineup_entries`, or the logo of an own channel, as `pack:` with the pack's id, the picture's checksum and its path (D185) |
| `library_categories`, `titles`, `episodes` | films and series, read on demand (D63): a title's kind, category, name, year, rating, poster, the source's key, what its source's list says, its details once opened, missing since, and what is transcoded of it (D150); a series' episodes by season and number |
| `library_reads` | source id, kind (films or series), when the last read worked, when it last ended, why it failed, how many titles it listed |
| `media_files` | item id, path or URL, container, codecs, duration, size, probed at |
| `accounts` | id, name, username, password hash, playlist token, lineup id, max connections, expiry, enabled, allowed outputs |
| `devices` | id, account id, MAC, label, model, default profile id, capability profile, state (pending, approved, blocked), pairing code, device secret hash, last seen |
| `profiles` | id, account id, name, hash of the PIN that switching to it asks for (D94) |
| `favorites` | profile id, lineup entry id, when added; per account until profiles came (D53, D94) |
| `progress` | profile id, title id, episode id, position, duration, finished, watched at; per account until profiles came (D65, D94) |
| `messages` | device id, text, created, delivered |
| `sessions` | stream sessions: account, device, item, source, mode, started, last seen, bytes |
| `jobs`, `job_runs` | schedule and history |
| `capture_log` | unknown requests (type, action, params, device, user agent), redacted like other logs |
| `settings`, `admin_users`, `admin_sessions`, `api_tokens` | configuration and access (D44) |

Migrations are versioned from the first schema. Schema v1 (M1) needs only sources, categories, channels, lineups and their entries, accounts, devices, sessions, capture_log and settings; the other tables arrive with the milestones that use them.

A lineup says both what an account sees of live TV and how it is presented (numbers, names, groups, logos); there are no separate packages (D45). Who may see which library of movies and series is decided in M3.

---

## 6. Source adapters

Each adapter provides: **catalog refresh**, **EPG refresh** where it has one, **play-time resolve**, and **health checks**. Adapter details below should be checked against each service's current documentation when implemented.

Each adapter also declares its **identity key** (section 4), what it **mirrors** and what it **fetches on demand**, whether its stream URLs **carry secrets** (then the hub never redirects), and its **limits**: connections, plus a request rate for API calls, with backoff on errors.

### 6.1 M3U + XMLTV

- Parse `#EXTM3U` headers (`url-tvg`/`x-tvg-url`) and `#EXTINF` attributes: `tvg-id`, `tvg-name`, `tvg-logo`, `tvg-chno`, `group-title`, `catchup*`.
- Sources can be a URL, a local file, or a file uploaded in the admin (D156); refresh on a schedule.
- XMLTV import is streamed, not loaded whole. Match by `tvg-id` first, then by normalized name.
- Identity: `tvg-id` when present and unique, else normalized name plus group. A channel whose `tvg-id` another comes to share, or no longer shares, is found by its name, and keeps its entry in every lineup.
- Numbers (D40): playlist order by default; `numbers: provider` uses `tvg-chno`. A listed channel takes its number back from one the source no longer lists, so a replaced playlist starts again from 1.
- Plain streams: redirect or proxy. Fuzz-test the parsers.
- Movie and series entries in the layout Xtream-style providers use in their playlists (`/movie/` and `/series/` addresses) are left out of live TV.
- A fetch that fails, or a playlist that lists no channels, leaves the catalog as it was, so a provider's error page cannot empty the lineup.

### 6.2 Xtream Codes

- Login and account (`player_api.php`), live/movie/series categories and lists, per-title info, short and full EPG (`xmltv.php`), stream paths for live, movie and episode, catch-up through `tv_archive` and timeshift URLs.
- Live channels and category lists are mirrored. Per-title info (`get_vod_info`, `get_series_info`) is fetched when someone opens a title, then cached; never crawl a catalog title by title, but for the lookup of missing posters where the administrator turns it on (D183).
- Respect `max_connections` from the account. Titles and descriptions in short EPG are often Base64.
- Credentials are in every URL, so they are redacted in all logs, and Xtream streams are always proxied.
- Reference: [protocol/xtream-api-notes.md](protocol/xtream-api-notes.md), written before the adapter from open-source clients and servers and community documentation.

### 6.3 Upstream Stalker portal

Comes in M3, with movies and series (D48).

- A Go implementation of the client side of the protocol, following the protocol notes: handshake, profile, optional login, channels, genres, guide, archive, VOD, series (all three shapes), watchdog.
- Live channels, genres and guides are mirrored. Movies and series are browsed through the upstream on demand (it pages 14 items at a time) and cached.
- Uses the registered MAC and device details the user configures, never anyone else's.
- Keeps the watchdog going while a stream plays.
- Both a source (we pull from it) and a test target for the conformance suite.
- **In place:** the client (`internal/adapters/stalker`), tested against a fake portal written from the notes, and portals as sources of live channels and guides: one session per source shared by its reads and its streams, links asked for as each stream starts, the box's own stream ended first at the source's limit, and the keep-alive while a stream plays (D76). Films and series are read a page at a time as devices browse them, each category a shelf of its own, in all three series shapes (D77), and the categories that the administrator picks for players, which take whole lists, in the background (D204).

### 6.4 Jellyfin

- First of the library adapters: its API is open and documented, and a Jellyfin container with generated clips makes adapter tests easy.
- Authenticate with an API key or user token; list libraries, movies, series, seasons, episodes, artwork; read playback info; optionally read Live TV channels and the guide. **In place:** an API key, with an optional user whose libraries boxes see; films, home videos, series and episodes with their artwork (D66). Live TV from Jellyfin is not read.
- Play by direct stream when the device can handle the file, otherwise remux or transcode. For full video transcodes, prefer Jellyfin's own transcoder (it may have hardware acceleration and it spares the LXC's CPU); Overscan's ffmpeg handles remuxes and audio-only transcodes. Decision made by the hub, not the adapter. **In place (D64, D68, D71):** the file as it is, or through Overscan's ffmpeg when the box cannot play its format or its sound; and, when the box cannot play its video, Jellyfin's own transcode to H.264 in MPEG-TS, with one sound track at a time, which the hub passes on, sought in and switched by asking for it again.
- Sync watch state back to Jellyfin as a later option.

### 6.5 Plex

- Authenticate with a Plex token; list library sections and items, artwork and media parts; stream the part or request a transcode. **In place:** a token, pasted in the admin; libraries of films and of shows, each a shelf, with their titles, details, episodes and pictures, the pictures fetched with the token that their kept addresses leave out; each film's or episode's file played as it is through the hub, and through Overscan's ffmpeg when the box cannot play its format or its sound; subtitle files beside a video (D72).
- The same transcoding preference as Jellyfin: Plex's transcoder for full video transcodes. **Not yet:** Overscan does not ask a Plex server to transcode, so video that the box cannot play from Plex goes through Overscan's own ffmpeg where the administrator lets it (D73), and otherwise plays as it is.
- Plex has documented its API since September 2025 ([plex-api-notes.md](protocol/plex-api-notes.md)); isolate it behind the adapter, and test against a real server, which has not been done yet.

### 6.6 Local files

- Watch configured root folders (allowlist, no escaping through symlinks).
- Probe with ffprobe, cache results.
- Identify titles from filename conventions and NFO sidecar files. Optional TMDB metadata with the user's own API key came in M4 (D88; TMDB's terms and attribution in `protocol/tmdb-notes.md`).
- Group episodes into seasons and series.
- **In place (D67, `library-folders.md`):** a folder is a source, opened so that nothing outside it can be read; it is read on demand and again after a quarter of an hour rather than watched; titles come from names, `.nfo` files and pictures; episodes group into seasons and series. ffprobe reads a file the first time it plays, and again when it has changed (D68).

### 6.7 Later

- Tvheadend, HDHomeRun, Enigma2, DVBLink and DVBViewer. Their public APIs and existing open-source clients are worth reading before porting.
- Dispatcharr, m3u-editor and similar tools need no adapter of their own: they publish M3U, XMLTV and Xtream, which the existing adapters read (principle 8).

---

## 7. Playback pipeline

### Modes

| Mode | When | Cost |
|---|---|---|
| **Proxy** (default) | Always, unless a source allows redirect. Keeps upstream URLs, credentials and tokens off devices, adds whatever user agent, header or token an upstream needs, and makes session counts exact. | Bandwidth through the server |
| **HLS relay** | The device asked for a continuous stream and the source answers with HLS: the hub follows the playlist and sends the segments as one MPEG-TS stream (D42). | Like proxy |
| **Redirect** | Opt-in per source, for URLs that carry no secrets, when the device can play the URL directly. Sessions are then estimated from the watchdog. | None |
| **Remux** | Right codecs, wrong container or protocol (e.g. MKV to TS, or to HLS), or a live stream whose timing is broken (*repair*, a switch per channel). `ffmpeg -c copy`. | Low CPU |
| **Remux + audio transcode** | The video plays but the audio does not (e.g. DTS or TrueHD). Copy the video, transcode the audio. | Low CPU |
| **Transcode** | The device cannot play the codec, resolution or bitrate, or image subtitles must be burned in. For library items, prefer the media server's own transcoder. | High; hardware acceleration optional |

### Links and sessions

- `create_link` returns an Overscan URL carrying a signed token (HMAC, bound to device and item). The token only needs to be valid when playback starts (about a minute). The session it opens carries reconnects, seeks, range requests and HLS segments for as long as the device keeps playing, so a short token never cuts off a long film.
- The hub resolves the real upstream address only when the URL is requested.
- Sessions are counted per source against its connection limit (and, from M6, per account against the account's limit). They close when the client disconnects, on idle timeout, or on watchdog silence for redirected streams.
- VOD supports HTTP range requests for seeking when proxied. Remuxed or transcoded VOD has no byte positions to seek in: restart ffmpeg at the new position first (simple), and add HLS VOD playlists cut at keyframes only if that proves too slow.
- "Shared tuner" mode (off by default): several local viewers of the same live channel share one upstream connection. **In place (D93):** a channel's tuner plays it once into a buffer on disk, which every box, Stalker client and recording on the channel reads.
- A stretch that a source sends again, after a restart on its side, is left out of every continuous stream, so a player gets each moment once (D43).
- Failover (M6): a merged lineup channel tries its next stream when one fails or its source is at its limit. A backup stream picked by hand for a channel can come earlier, for a household with a second provider.

### Device capability profile

Starts from the datasheet-level facts for the MAG322w1 (HEVC and H.264, a range of audio codecs including Opus after the 2019 firmware, SRT and text MKV subtitles) and is then **measured**: a probe page served by Overscan runs on the box, tries test streams through the player API, and reports what actually works. Profiles are editable and stored per device. **In place (D68, D70):** the datasheet's profile, which a box starts from; and the playback check, on the box's *Settings*, which plays 23 clips that ffmpeg makes on the server, one for each sound codec, video codec, 10-bit or 4K picture and file format that films have, and asks the viewer after each whether it plays, since the box's player reports a start even when it cannot decode the sound. The server keeps what each box's check found, and a box never checked plays as the last box of its model that was. The admin lists what each box plays and can forget it, so that checking again is how a profile changes; editing one by hand waits until a box needs it. What the box's player says of each clip is kept too, to learn whether a later check can read some answers from it.

Expect most H.264 and HEVC files to direct-play. Audio codecs and image-based subtitles are the likely trouble, so budget for remuxes and audio transcodes rather than video transcodes.

### Subtitles, audio tracks, resume

- External subtitles delivered as SRT or WebVTT.
- Image-based subtitles (PGS, VobSub) that the box cannot render need burning in, which means a full video transcode; offered per title, off by default.
- Audio and subtitle track selection through the player API.
- Resume positions stored per profile and updated while playing.
- **In place (D65, D68, D69):** text subtitles beside a file in a folder, and those that Jellyfin gives, reach the box as SRT through the hub, moved earlier for a stream through ffmpeg that starts part way through; the box shows the text subtitles in a file it plays as it is itself; a converted stream carries every sound track, and the box picks among them; resume per account, and per profile since M5 (D94).

### Artwork

Logos and posters go through Overscan: fetched once, resized to what the screen asks for, converted to JPEG or PNG, and cached on disk with a size cap. The MAG322w1 also shows WebP and SVG, but JPEG and PNG stay the default until decode times are measured on the box. Devices never fetch artwork from upstream, which also keeps media-server tokens (Plex artwork URLs carry one) off devices.

---

## 8. Stalker API server

The contract is [`protocol/stalker-protocol-notes.md`](protocol/stalker-protocol-notes.md). Implementation notes:

- **Endpoints:** `/portal.php`, `/stalker_portal/server/load.php`, `/server/load.php` under any base, and the UI at `/c/`.
- **Identity:** devices keyed by the `mac` cookie. An unknown MAC returns 401 and appears in the admin's pending devices, where one click approves it; auto-registration stays an admin toggle, off by default. `do_auth` is answered `true` for any login, since the approval is what lets a device in. Blocked devices get a profile with `blocked=1`.
- **Tokens:** a new handshake issues a new token and invalidates the old one. Missing or stale tokens return `Authorization failed.` or 401.
- **Shapes:** numbers as strings, empty lists as empty arrays, paging of 14 items, `{"js": ...}` wrapper. Unimplemented actions return 404 so clients fall back.
- **Modules:** `stb`, `itv`, `epg`, `tv_archive`, `vod`, `series`, `account_info`, `watchdog`.
- **Films and series:** films in `vod` and series in a `series` module of their own, a series' seasons read from its source when a client opens it (D74), and every film and episode played as it is, with range requests (D75). The inline shape on `vod`'s lists is not served: it would have Overscan read every listed series from its source as a client scrolls (D22). The upstream adapter reads all three shapes (6.3).
- **Messages:** the watchdog `get_events` call is the channel for messages to a box. Our own MAG UI gets them through the device API.
- **Capture log:** unknown actions and parameters are stored, redacted, for later analysis.
- **Compatibility matrix:** tracked per client and version in [`compatibility.md`](compatibility.md).

The protocol notes come from a client that has only been tested against fakes, so treat them as a strong hypothesis, and fix them where a real client or box disagrees.

---

## 9. MAG portal UI

### Constraints

- The MAG322w1's browser (WebKit 538.1 on firmware 2.20.14 and 2.20.16) runs ES5 and nothing newer. Flexbox, transforms and animations need the `-webkit-` prefix, there is no grid, and there is no `localStorage`. The CPU is weak (750 MHz dual-core MIPS) and memory small (512 MB RAM). The user agent that Stalker clients send for a MAG box (WebKit 533.3) imitates an older model, so it says nothing about this browser.
- Input is a remote control through key events. Everything must work with D-pad, OK, Back and number keys.
- Playback, device identity, storage and windows come from the box's JavaScript API (`gSTB` and friends), which Infomir documents publicly.
- MAG emulators such as StbEmu (which can emulate a MAG322) run the same page in a modern WebView. They are handy for functional tests and tell us nothing about performance or the old engine.

### Probe first (done)

The first M1 task was a probe page on the real box, because its answers would decide the toolchain. It is a static page and a small endpoint that records what the page reports: the real user agent, missing ES5 built-ins, newer JavaScript and DOM features, CSS support, storage, XHR, image formats, the `gSTB` API and its version, the viewport and the output mode. Its results from the MAG322w1 settled the toolchain below (D32). A later version of the page measures playback capabilities (section 7).

### Device API (decided)

- JSON under `/api/device/v1/`, built for the box: one request per screen where possible, server-side paging sized to the UI, artwork URLs at the size each screen draws, numbers as numbers. Documented in [`api/device.md`](api/device.md).
- **Version 0** (M1) has a session, the channel list and play links. It knew a box by its MAC address alone until pairing (D37, D39).
- **Pairing** (D39). On first load the page sends the MAC and model from the JavaScript API. An unknown box gets a secret to keep and shows a six-digit code, and the administrator approves it by the code (`overscan devices approve`, later under Devices → Pending). Approval links the box to an account and pairs it with the secret, so a copied MAC alone is not enough; the Stalker API refuses a paired box's MAC. A box that loses its secret pairs again. The box has no `localStorage` and its `stbStorage` does not survive a restart, so the page keeps the secret in a cookie, with a copy in a file saved with `gSTB.SaveUserData` (D38).

### Resolution (decided)

- One layout, not separate skins. Design on a 1280×720 reference grid and size everything in `rem` units from a root font size computed at boot from the viewport. No CSS transforms, which are costly on this hardware.
- Request artwork from the server at the matching size.
- The box draws pages at its graphics resolution, a setting separate from the HDMI output mode, and scales them up to the output: with 1280×720 graphics and 1080p output, pages get 1280×720. The MAG322w1 offers no graphics resolution above 1280×720, so it is measured there. A box that offers 1920×1080 gets the same layout, measured when one is tested; if it is sluggish there, the docs recommend 1280×720 (a setting on the box, no code).
- 576 and 480 (SD) modes are out of scope for v1.

### Themes (decided, D41)

- The one layout wears a theme: colours, fonts, background, logo and the look of the focus. Overscan ships its own theme, and the administrator can install others. **In place (D97):** a theme names the background and text colours, an accent, the colours of the focus, the font, the corners and a name shown beside the mark; pictures and a theme's own stylesheet are left out for now.
- A theme is a small file of named values, and the server turns it into a stylesheet that loads after the page's own. The box's browser matches Safari 7 and 8, which predate CSS custom properties, so the browser cannot do the substitution itself; the server rewrites the page's whole stylesheet instead (D97). An advanced theme could add a stylesheet of its own, with no promise that it keeps working when the page changes; the first format leaves that out.
- Themes change the look, not the layout or the behaviour, so there is still one layout to build and test.
- No theme that imitates another product's portal ships with Overscan or enters the repository (clean-room policy).

### Tooling (decided; settled by the probe, D32)

- **TypeScript for types, a separate compiler for ES5.** TypeScript 6.0 deprecated `target: es5` and `--outFile`, and TypeScript 7.0, the Go-native compiler, removed them ([TypeScript #62196](https://github.com/microsoft/TypeScript/issues/62196)). Pinning TypeScript 6 would work for now, but it is the last release of the JavaScript-based compiler, so it is a dead end. Instead:
  - type-check with `tsc --noEmit`, using the `es5` and `dom` libraries (TypeScript keeps both) so that newer built-ins such as `Map`, `Set` and `Promise` are errors unless we ship our own tiny implementation;
  - emit ES5 with Babel or SWC, bundle with a bundler whose own glue code is ES5 (Rollup has a setting for this), and minify with terser at `ecma: 5`;
  - keep the guard: parse the final bundle with an ES5-only parser (for example acorn at `ecmaVersion: 5`) and fail the build on anything newer;
  - avoid syntax whose ES5 output needs newer built-ins: `for…of` over anything but arrays, spreading iterables, generators, `async`/`await`;
  - lint against what those libraries declare but the box lacks: `fetch`, `URLSearchParams`, `TextDecoder`, `Intl`, `localStorage` and XHR's `json` response type;
  - no polyfills: the box has every ES5 built-in, and the newer ones it lacks are already type errors.
- **CSS through Autoprefixer**, since flexbox, transforms and animations need the `-webkit-` prefix on the box. Its browser target is Safari 7, which the probe results match.
- No UI framework; a tiny view and focus-navigation layer. Hand-written ES5 stays the fallback for any hot path that proves too slow on the box.
- A browser dev mode with a `gSTB` shim and keyboard mapping, plus testing on the real box. StbEmu with a MAG322 profile covers functional checks.
- Review Infomir's example mini-portal and community frameworks for ideas, subject to their licences.
- **Updates must reach the box:** versioned asset names, a no-cache entry page, and a "reload portal" action in Settings, since set-top browsers cache aggressively.

### Screens

| Screen | Notes |
|---|---|
| Boot and identity | Reads the MAC and model from the box, shows a pairing code if the box is not approved yet, and shows errors with a clear message. |
| Home | A row of large tiles, Live TV first, then Movies, Series and the rest, as many TV home screens have; continue watching, favorites and recent below them. Our own design: the clean-room policy rules out copying the look of a portal skin. |
| Live TV | Channel list with now/next, zapping, number entry, last channel, group switching. |
| Guide | Time grid, past days where catch-up exists. |
| Movies, Series | Categories, details, resume, audio and subtitle selection. |
| Search | On-screen keyboard. |
| Favorites | Per profile. |
| Settings | Language, time zone, PIN, diagnostics (version, last request, memory), reload portal. |
| Messages | From the admin. |
| Radio | Stations apart from Live TV (M4, D87). |
| Recordings | Recording from the guide, Live TV and full screen (M4 and M5, D89 and D98); a list of the household's recordings, and recording by time (M5, D100 and D101). |

Performance rules: small DOM, no layout thrash, lazy images at small sizes (thumbnails produced by the server), memory checks in the diagnostics screen. Targets to validate in M1: a visible response to a key press within about 150 ms, and the channel list on screen within about 3 s of the page loading.

---

## 10. Admin UI and REST API

### Pages

Dashboard (health, active streams, devices) · Sources (add, test, refresh, errors) · Lineup (reorder, rename, hide, regroup, EPG mapping with fuzzy match and manual fix; rules, merges and several lineups from M6) · Libraries · Devices (pending approvals, label, account, profile, block, message, last requests) · Accounts (one household account until M6, then logins and limits) · Activity (who is watching what) · Profiles · Jobs · Logs · Settings · Admin users.

Until the admin exists (M2), sources are declared in the config file and devices are approved with a small CLI. From M2 the admin manages both; a source in the config file is imported once and then edited in the admin (D46).

### Tech

- Server-rendered Go templates with htmx and a little JavaScript, embedded in the binary.
- REST API first, documented with OpenAPI. API tokens for automation.
- Admin sign-in (D44): one administrator, with an argon2id password hash set on the server with `overscan admin password`, which also resets a forgotten one. Sessions are kept in the database; forms and API writes carry CSRF tokens; failed sign-ins are slowed down. The admin shares the portal's address unless `admin_listen` names another. Optional reverse-proxy header auth later.

---

## 11. Security and privacy

| Area | Approach |
|---|---|
| Exposure | Made for the home network (D128), and LAN-only by default. Away from home, devices reach it through a VPN into the home network. The documentation advises against exposing it to the internet; whoever does so anyway puts it behind a reverse proxy with TLS, which the configuration names so that it can say who each client is (D119). |
| Device identity | A MAC is weak identity. New devices wait for approval in the admin, and the MAG UI also holds a device secret issued at approval. Optional per-device login for Stalker clients; auto-registration off by default. |
| Admin | An argon2id password hash set from the command line, sessions in the database behind HttpOnly and SameSite=Strict cookies, CSRF tokens, slowed-down failed sign-ins, and an optional address of its own (D44). |
| Secrets at rest | Source addresses and credentials, and the channels' stream addresses that carry them, encrypted with AES-256-GCM under a key file kept outside the database, readable by its owner only (D46). |
| Logs | Redaction of credentials, tokens and hardware ids (serials, signatures) by default, the capture log included. MAC addresses appear in the log, which stays on the server, so that devices can be approved from it; the support bundle keeps only their maker's half. |
| Stream tokens | HMAC-signed, bound to device and item, valid for about a minute to start a session; sessions end on disconnect or idle. |
| Outputs (M6) | M3U and Xtream clients send credentials in URLs by design, so outputs are LAN-only by default. Playlist tokens can be rotated; per-account connection limits. |
| Artwork | Fetched and served by Overscan, so upstream hosts and media-server tokens never reach devices. |
| SSRF | Overscan only fetches configured source URLs and the upstream addresses they resolve to. A source can be kept to public addresses, which refuses private, loopback, link-local and reserved ones for everything fetched for it (D121). |
| Local files | Allowlisted roots, symlink handling, no path traversal. |
| ffmpeg | Argument arrays only (no shell), protocol allowlist, resource limits, sandboxing via systemd where possible. |
| Parsers | Fuzz M3U, XMLTV and JSON parsers. Size and time limits. |
| Dependencies | Minimal, pinned, scanned in CI. |
| Telemetry | None. |

---

## 12. Tech stack (proposed)

- **Language:** Go.
- **Module path:** `overscan.gureet.ca`, a vanity import path. The subdomain serves a `go-import` meta tag over HTTPS that points at the repository, from its `gh-pages` branch (D80).
- **HTTP:** standard library `net/http` with a small router.
- **Storage:** SQLite in WAL mode through ncruces/go-sqlite3, a pure-Go driver (no cgo; D34), with versioned migrations embedded in the binary and queries written by hand.
- **Media:** `ffmpeg` and `ffprobe` as subprocesses; VAAPI optional.
- **Admin:** Go templates + htmx, embedded with `go:embed`.
- **MAG UI build:** TypeScript for type checks, Babel or SWC for ES5 output, an ES5-output bundler, terser, an ES5 parse guard and Autoprefixer, with no polyfills (section 9).
- **Logging and metrics:** `log/slog` and `/healthz`. A Prometheus-format `/metrics` waits until after 1.0 (D116).
- **Config:** YAML file plus environment overrides for infrastructure (addresses, paths, key file, log level). Everything the admin edits lives in the database. Sources declared in YAML are imported once, at start, and from then on edited in the admin (D46).
- **Release:** archives for `linux/amd64` and `linux/arm64` built by `tools/build-release.sh`, a Debian package of each, and a `Dockerfile` that builds an image from the archive's binary (D116). From 1.0, a full release also publishes that image, built from its own archives, on `ghcr.io` (D131). A package repository, signed releases and a script for the Proxmox host wait until after 1.0.
- **CI:** GitHub Actions, kept lean while the repository is private, because free minutes run out quickly.
- **Keeping a Rust option open:** core logic behind interfaces, a documented schema, black-box conformance tests, UI and admin assets separate from the server. These seams pay for themselves anyway (tests, other implementers); add an interface where there is a second implementation or a test double, not by default.

---

## 13. Repository layout

```
overscan/
├─ README.md  LICENSE  CONTRIBUTING.md  CODE_OF_CONDUCT.md  SECURITY.md
├─ docs/
│  ├─ plan.md  protocol/  api/  devices/  decisions.md  clean-room.md  testing.md  compatibility.md
│  └─ images/  logo/
├─ cmd/overscan/
├─ internal/
│  ├─ adapters/{m3u,xtream,stalker,jellyfin,plex,local}
│  ├─ catalog/  epg/  lineup/  hub/  media/  artwork/
│  ├─ portal/{device,stalker,m3u,xtream,hdhr}
│  ├─ accounts/  devices/  admin/  jobs/  store/  config/
├─ web/{probe,mag,admin}/
├─ conformance/{stalker,xtream}/   black-box suites and fictional fixtures
├─ deploy/{systemd,docker,lxc}/
└─ tools/
```

---

## 14. Milestones

Sizes are relative effort: S small, M medium, L large.

Every milestone ends with a short hardening pass: the security checklist (section 11) applied to what is new, docs, packaging, and from v0.1 on an upgrade test from the previous release.

### M0: Foundation (S), done
Repository, README, licence, docs skeleton, CI skeleton, `docs/clean-room.md`, `docs/decisions.md`, logo. **No code.**
*Done when:* the first commit is on `main` and the plan and protocol notes are in `docs/`.

### M1: Hello MAG (M)
Order matters: the probe page comes first, because the box's real browser decides the UI toolchain. Most of the rest needs no hardware.
- Probe page on the MAG322w1 (section 9). **Done.**
- Go module, config, SQLite, migrations; schema v1 with one household account and a default lineup. **Done:** the store (D34), with the household account and the default lineup in schema version 1; later M1 work adds its tables in new migrations.
- Stalker API: handshake, profile, `do_auth`, genres, channels, `create_link`, `watchdog`, `account_info`; unknown actions return 404 and go to the capture log. **In place:** the handshake, profile, `do_auth`, `account_info`, `watchdog`, genres, channels, `create_link`, 404s and the capture log ([protocol notes](protocol/stalker-protocol-notes.md), section 11).
- Device registry with pending approvals (approved from the CLI until the admin exists). **In place:** the registry (schema version 2) and the `overscan devices` commands to list, approve, block and remove devices; the Stalker API adds unknown devices as pending.
- One M3U source, declared in the config file. **In place:** M3U sources in the configuration file, read at start and on a schedule, with stable channel IDs, missing channels kept for 7 days, and new channels numbered into the default lineup (D35), in playlist order unless a source asks for its own numbers (D40).
- Stream hub, minimal: signed links, sessions, proxy mode, the source's connection limit. **In place:** links signed with a key held in memory, sessions that carry reconnects and HLS segments, proxying of continuous streams and HLS (playlists rewritten so every address goes through the hub), HLS relayed as MPEG-TS to a player that asked for a continuous stream (D42), stretches that a source sends again left out (D43), and per-source limits (D36).
- Device API v0 and a minimal MAG page: list channels and play one. **In place:** the device API ([`api/device.md`](api/device.md)), with sessions, the channel list and play links; boxes are known by MAC address until pairing (D37). The first MAG page ([`web/mag/`](../web/mag/README.md)), served at `/c/` and `/stalker_portal/c/`, waits for approval, lists the channels by group and plays them through the hub; it plays channels with picture and sound on the MAG322w1.
- Pairing: the MAG page keeps a device secret, so that a copied MAC address alone is not enough (section 9). **In place:** D39; the box shows a code, approved with `overscan devices approve <code>`, and the Stalker API refuses a paired box's MAC address. A box is paired only by that code (D165).
- An admin-only debug playlist of the lineup, behind the admin token, to test the hub in VLC before the MAG page exists (not the M6 output). **In place:** `overscan debug playlist` prints its address; the token lives in the data directory. [`trying-it.md`](trying-it.md) says how to try what works so far. **Taken out again** (D177): the outputs do the same for any account.
- Conformance suite harness with the first scenarios; the reference client connects. **In place, the reference client still to connect:** [`conformance/stalker`](../conformance/README.md) runs Overscan with a fictional lineup and checks sign-in, unknown and blocked boxes, tokens, genres, channel lists, links and the keep-alive call over HTTP.
- UI toolchain settled from the probe results. **Done:** D32 and D33.
- LXC install script and systemd unit, since the first target is an LXC. **In place:** `install.sh` and a sandboxed `overscan.service` in the release archives, and [`install-lxc.md`](install-lxc.md). ffmpeg joined the install with stream repair (D57).
- Soak-test baseline. **In place:** `tools/soak` and a weekly ten-minute run in CI ([`testing.md`](testing.md)), with a first baseline; the 24-hour run on the LXC is still to do.
*Done when:* the MAG322w1 plays a channel from an M3U source, the reference client lists the same channels, the probe results are written up, and the soak test records RAM and CPU.
*Status:* the MAG322w1 plays channels from an M3U source, with pairing and playlist numbering (v0.0.6); the probe results are written up and the soak baseline recorded. The reference client still has to connect.

### M2: Live TV (L), ending in v0.1
- XMLTV and portal guides, matching, now/next and day guides; only lineup channels imported, past days pruned by catch-up window. **In place:** each source's guide read into the database, an Xtream server's or the one a playlist names, matched by guide ID and then by name (D51); Stalker clients get now, next and day guides, and the device API has the calls that the new MAG page will use.
- The Xtream adapter for live TV, with request limits and backoff. The upstream Stalker adapter moves to M3 (D48). **In place:** Xtream sources in the admin and the configuration file, read through the API one request at a time, with the account's limit of streams kept, stream addresses made at play time, and a playlist source able to become an Xtream one with its channels kept (D50).
- Lineup basics: hide or include channels, one at a time or a whole category at once, renumber, rename, regroup. Large provider lists are unusable on a box without them. Edits survive refreshes, and numbers set by the administrator are pinned (D47). **In place:** the admin's Lineup page and its API.
- Stream repair: a switch per channel for streams that stutter, skip or replay, which passes the stream through ffmpeg with `-c copy` to rebuild its timestamps without re-encoding (section 7). ffmpeg joins the install. **In place:** the switch on the Lineup page and in its API; ffmpeg reads the stream from a pipe after the repeat filter and writes it to another, and a stream that it cannot read plays as it is (D57). `install.sh` installs ffmpeg, and `overscan debug channel -repair on` or `off` compares a channel with and without repair. *Repair every channel* makes repair the default, which each channel can follow or override (D58).
- Categories, favorites, numbers, parental PIN. **In place:** favourites per account and a recent list per box (D53), and the parental PIN with locked groups and channels (D55).
- Artwork proxy for channel logos. **In place:** Overscan keeps its own copies of logos, scaled down (D54).
- Admin v0: sign-in (D44), sources in the database with their secrets encrypted (D46), lineup, devices with pending approvals, the household account, capture log. **In place:** all of these pages and the JSON API ([`api/admin.yaml`](api/admin.yaml)), with an overview of what is playing; the household account is the only one and has no page of its own yet.
- MAG live TV and guide screens, and the home screen, built on the theme layer with Overscan's own theme (section 9). **In place:** Home in two looks, Live TV with a small player, the info banner, the guide, search and settings, in Overscan's own theme (D52); the theme layer for other themes waits for M5 (D41).
- **v0.1.0:** packaging (LXC script, Docker), backups, the redacted support bundle, a security pass over everything so far. A private release: the repository stays private for now (D49). **In place:** `overscan backup`, a consistent copy of the database while the server runs, with [`backup.md`](backup.md) on what to keep and how to restore it; Overscan's files are readable by their owner only, whatever the umask. The admin offers the support bundle, now on its *Settings* page (D59): the version and settings, the state of sources, lineup and devices, what is playing, the capture log and the log's last 1,000 lines, without addresses, logins or more than a MAC address's maker. Each release archive holds a `Dockerfile` and a `compose.yaml` ([`install-docker.md`](install-docker.md)), which CI builds and checks. The security pass is written up in [`security.md`](security.md): the model, what is in place, the known limits, and what the review changed, with fuzz tests for HLS playlists, the stream analyser and the repeat filter.
*Done when:* a full Xtream lineup with guide works on the box and in the reference client, the admin can fix numbering and grouping, and v0.1.0 is tagged.
*Status:* the first phase, admin v0 with lineup editing, is in place (v0.0.10 to v0.0.12), and so are Xtream sources and the guide (v0.0.13 to v0.0.15). The new MAG interface passed its test on the box (v0.0.16 and v0.0.17). Stream repair and the v0.1.0 packaging are in place (v0.0.18 onwards); v0.1.0 waits for its test on the box and in the reference client.

### M3: Libraries (L)
- The admin's redesign (D59): the TV interface's look, a rail on the left and tabs on a phone, and a *Settings* page; then the Overview, Lineup, Sources and Devices pages in that design. **In place:** the look, the rail, the tabs and the *Settings* page; the Overview, with a *To do* list of what needs the administrator, such as a box waiting with its code to approve; the Lineup, where a channel opens in a panel beside the list, ticked channels bring up a bar of actions, and a group's actions sit in its head; Sources, each with its state and its setting for new categories, and a choice of type when adding one; Devices, with pairing by code first. The Lineup page is now *Live TV*, beside *Movies* and *Series*, which hide, rename and order the shelves of films and series and hide titles (D79).
- Live TV after v0.1.0-rc.2, from tests on the box. **In place:** while the focus moves through Live TV's groups, a group's channels show first as text, and a box can choose to open groups with OK only (D62); a stream that starts part way through a packet is read from its first whole packet (D60); and repair can reach channels whose address is HLS, behind a setting of its own (D61).
- Jellyfin, then local files, then Plex; metadata and artwork. **In place:** Jellyfin servers as sources of films and series, read with an API key, as one user or for every library, each library a shelf, read again after a quarter of an hour, and their files played as they are through the hub (D66); and folders on the server, read by the names, `.nfo` files and pictures that Kodi, Jellyfin and Plex use, each folder a shelf, their files played by the hub itself (D67); and Plex servers as sources of films and series, read with a token, each library a shelf, their files played as they are through the hub (D72).
- The upstream Stalker adapter (section 6.3, D48): live channels, genres and guides mirrored, movies and series browsed on demand. **In place:** portals as sources of live channels and guides, read as the box that the provider registered, with links asked for at play time and the keep-alive while a stream plays (D76), and their films and series read a page at a time as devices browse them (D77).
- Movies and series from Xtream and upstream Stalker sources, browsed on demand with caching. **In place:** Xtream sources' films and series, each list read in one request when a box first asks for it, details and episodes when a title is opened (D63); the admin's *Sources* page says what the reads found. A Stalker portal's are read a page at a time as boxes and clients browse them (D77), and those picked for players in the background (D204).
- Movies and series in the device API, the MAG UI and the Stalker API (inline series shape first); resume; subtitles and audio tracks. **In place:** the device API, and the MAG page's *Movies* and *Series*: shelves, details, episodes, playing with seeking and pausing, the next episode, and resume, with progress kept per account (D65); sound tracks named as the server knows them (D68), and subtitles from beside the file, from Jellyfin, or in the file itself (D69); and the Stalker API's films in `vod` and series in a `series` module, a series' seasons read when a client opens it rather than inline (D74), each played as it is (D75).
- Playback: direct play through the proxy with range requests, then remux and audio-only transcode, seeking by restarting ffmpeg, and full transcodes last (preferring the media server's transcoder). **In place:** direct play through the hub, which passes on range requests (D64); a file whose format or sound the box cannot play goes through ffmpeg, which copies its video into MPEG-TS and converts the sound to Dolby Digital, and a seek starts ffmpeg again at a picture (D68); video that the box cannot play, from a Jellyfin source, goes through Jellyfin's transcoder (D71); and, where the administrator lets it, video that the box cannot play from any other source goes through Overscan's own ffmpeg, which makes H.264 of it at up to 1080p, mapping a high dynamic range to the standard one, for up to three titles at a time (D73). Each of the three is a setting of its own: the conversion and Jellyfin's transcoding on at first, Overscan's own transcoding off (D78).
- Capability profiles measured by the probe page. **In place:** the playback check, from the box's *Settings*, kept per device and used to decide which films go through ffmpeg (D70).
*Done when:* a movie and an episode from each source play on the box with seek and resume, and unsupported formats are remuxed or transcoded automatically.
*Status:* done, and released with M4 in v0.3.0, on 19 November 2026; there was no v0.2.0 release. Its pre-releases: the admin's redesign and the Live TV follow-ups (v0.2.0-alpha.1 to alpha.4), Xtream films and series on the MAG page (alpha.5), Jellyfin sources (alpha.6), folders (alpha.7), the sound of films that the box cannot play converted, with subtitles (alpha.8), the playback check that measures what each box plays (alpha.9), Jellyfin's transcodes of the video a box cannot play (alpha.10), Plex sources (alpha.11), transcodes with Overscan's own ffmpeg (alpha.12), the Stalker API's films and series (alpha.13), the upstream Stalker source (alpha.14), and fixes to playing films and series on the box (alpha.15).

### M4: Catch-up, recording, parental control (M)
Each phase ends with a pre-release of v0.3.0 (`v0.3.0-alpha.N`), as M3's phases did with v0.2.0.
- Archive passthrough from sources that have it: Xtream servers, playlists that describe their catch-up, and Stalker portals, on the box and for Stalker clients. **In place:** a channel whose source keeps an archive plays its past programmes from it, through the hub, with the source's login kept on the server; the box's guide marks them and goes back as far as the archive, and the page seeks by asking again from a time (D81); a playlist's channels play their archives as its catch-up attributes say (D82, [catch-up notes](protocol/catchup-notes.md)); a Stalker portal's play at the link that the portal gives for the programme, which the box's player seeks in with byte ranges (D84); Stalker clients see the archive flags and the programmes marked, and play them with `tv_archive/create_link`; and a read of a guide keeps the past that the read before had (D83).
- Full parental control, adult marks: the PIN for films and series as for channels (D55, D79), and the marks that sources give. **In place:** shelves of films and series, and titles, are locked in the *Library*; the box marks a locked title, hides its picture and its details until the PIN is typed, and plays it only with the PIN; Stalker clients do not see locked titles (D85). Xtream servers', Stalker portals' and playlists' marks for adults are kept, and lock, hide or do nothing, as a setting says, locking at first (D86, D91).
- Radio. **In place:** the radio stations that Xtream servers and playlists list are marked in the lineup; the box plays them on a *Radio* screen, without a picture, and a setting keeps them out of its Live TV (D87).
- Optional TMDB metadata for local files, with the administrator's own key. **In place:** with a key given on the *Settings* page, the films and series in folders that lack a poster or a plot get what their folders leave out from TMDB, found by the TMDB ID in their names or `.nfo` files or by name and year, looked up in the background one request at a time; a series' episodes when a box opens it (D88).
- Local recording and timeshift (optional). **In place:** recordings made on the server, off until the administrator gives them room: a box records a programme from its guide, the server plays the channel through the hub as a device of its own, within its source's limit, and writes it to a folder that a folder source reads, so that boxes play it on *Movies*; the admin lists, calls off and deletes them (D89). Timeshift, behind a setting that starts off: the server keeps the last minutes of the channel a box watches in a buffer on disk, while it watches, so that the box can pause live TV and go back in it (D92).
*Done when:* a past programme plays on the box, with seeking, from each kind of source that keeps catch-up (an Xtream server, a playlist, a Stalker portal), and a Stalker client sees and plays the same; a recording made on the server plays back on the box; a locked or adult film asks for the PIN on the box and is hidden from Stalker clients; a radio station plays; and a folder's titles get TMDB details once a key is set.
*Status:* done, and released with M3 in v0.3.0, on 19 November 2026. Its pre-releases: catch-up from Xtream servers and playlists (v0.3.0-alpha.1) and from Stalker portals (alpha.2), locks on films and series with sources' marks for adults (alpha.3), radio (alpha.4), TMDB for folders (alpha.5), recordings (alpha.6), the milestone's hardening (alpha.7), and timeshift (rc.1, D92). The *Done when* was checked against fake panels, a fake portal and TMDB, the conformance suite as a Stalker client, and the MAG page in a desktop browser with a stand-in for the box's player. Most of it has still to be tried on a MAG box and with real providers.

### M5: Households (M)
Each phase ends with a pre-release of v0.4.0 (`v0.4.0-alpha.N`), as M4's did with v0.3.0. In this order:
- Shared-tuner mode (section 20, open question 1), off by default: one connection to a source serves every local viewer of a channel, whether boxes, Stalker clients or recordings, and counts once against the source's limit. Sharing a connection between screens is between the subscriber and their provider (section 2). **In place:** a setting on the *Settings* page that starts off; while it is on, a channel's tuner plays it from its source into a buffer on disk, as timeshift's does, and every screen on the channel reads the buffer, counting once against the source's limit, so that a box can record the channel it plays on a source that allows one stream (D93).
- Several profiles per account, switchable on the box, each with its own favourites and resume points. A household that adds no profile sees no change. **In place:** the admin's *Devices* page adds, renames and removes profiles, gives one a PIN, and chooses the profile each device plays as; once there are two, a box shows the one watching on Home and switches with the yellow key or from *Settings*, asking for the profile's PIN if it has one. The account's first profile took its favourites and resume points; recent channels, the box's own settings and the parental PIN stay as they were (D94).
- Expiry: the administrator sets the account's end date; past it, boxes and Stalker clients play nothing. **In place:** the *Settings* page's *Household* card sets the last day the household's account plays; past it, the box says that the account has ended, with the date, and plays nothing, Stalker clients are refused as blocked devices are but still read the date, and the account's recordings stop (D95).
- Messages and events: the administrator sends a message to one box or to every box, which shows it once. **In place:** the admin's *Devices* page sends a message to one box or to every box that runs Overscan's page; a box shows it within five minutes, over whatever is on screen, until the viewer closes it, and the admin sees which boxes read it. Stalker clients get none, and no other events are sent, until an allowed source says how a portal sends them (D96).
- Installable themes (D41): the administrator adds a theme in the admin, for the household or for a profile. **In place:** the *Settings* page's *Themes* panel installs a theme file, which Overscan checks for what it holds and for colours that stay readable, and chooses the household's theme and each profile's; a box shows its profile's theme, else the household's, within five minutes. A theme changes the page's colours, its corners and font, and the name beside the mark (D97).
- Compatibility matrix for third-party Stalker clients (OTT Navigator, TiviMate) and MAG emulators (StbEmu), from tests with those apps. **So far:** [`compatibility.md`](compatibility.md) says how to connect each app and what Overscan gives it; what each does waits for tests with the apps.
- The milestone's hardening: the security checklist on what is new (text and themes from the admin shown on boxes above all), docs, and an upgrade test from v0.3.0.
*Done when:* two profiles on one box keep their own favourites and resume points, and the box switches between them; an account past its end date is refused on the box and in Stalker clients, which see the date; a message from the admin shows on the box; a theme installed in the admin changes the box's look for the household or for one profile; with the shared tuner on, two boxes on one channel, or a box and a recording of that channel, use one connection to the source; and a compatibility matrix says what OTT Navigator, TiviMate and StbEmu do with Overscan. A household that adds no profile, sets no end date, sends no message and installs no theme sees nothing change.
*Status:* built, and released in v0.4.0 on 20 November 2026, before tests on the box and with the apps. Its pre-releases: the shared tuner (alpha.1), profiles (alpha.2), the end date (alpha.3), messages (alpha.4), themes (alpha.5), and the review with the docs (alpha.6); then, from the first box tests, recording from Live TV and full screen (alpha.7), and recording a channel from now on, with or without a guide, until its programme ends or until it is stopped (alpha.8, D98); then, in alpha.9, each box's own choice of how such a recording ends, with the household's as the default (D99), a *Recordings* screen on the box that lists the household's recordings (D100), and recording a channel at a time set on the box (D101). v0.4.0 is alpha.9's code. The compatibility matrix waits for tests with the apps, and most of M5 has still to be tried on a MAG box.

### M6: The household IPTV hub (L)
The all-in-one stage: every player in the house gets a curated lineup through the protocol it speaks. Details in section 21. Each phase ends with a pre-release of v0.5.0 (`v0.5.0-alpha.N`), as M5's did with v0.4.0. Every output starts off. In this order:
- Accounts with logins. The admin gets an *Accounts* page. An account has a name, a username, a password kept as an argon2id hash, a playlist token that can be rotated, its lineup, a limit on its streams at once (none at first), its end date (D95) and the outputs it may use (none at first). Devices move between accounts; profiles, the parental PIN and the theme stay the account's. The household's account stays as it is, without a login until one is set. The hub counts each account's streams against the account's limit as well as each source's (D36), and the *Overview* names the account of each stream. Wrong passwords are slowed down as the admin's are (D44). **In place:** the *Accounts* page and the API's `accounts` paths add accounts, each with a card for its name, limit of streams, end date, parental PIN, theme and login; a new account sees the household's lineup and takes its PIN and theme; the *Devices* page moves a device to another account and lists each account's profiles; the hub counts each account's streams against its limit before its source's, and the *Overview* names each stream's account once there is more than one (D102). Each card also chooses the sources that the account uses, every source or only those ticked, and its devices and players list and play only what comes from them, which the hub holds to (D114).
- M3U and XMLTV output per account, behind a setting of the whole server that starts off and a switch of each account's: `/playlist/<token>.m3u` and `/epg/<token>.xml.gz` first. Every link in them plays through the hub as the account, never at a source's address or with a source's login; catch-up attributes as [catchup-notes.md](protocol/catchup-notes.md) describes; the guide holds only the channels the account sees, in UTC. **In place:** the *Accounts* page's *Outputs for players* switch, and each account's *Playlist and guide*, serve the account's playlist and guide at addresses with its token, which the card shows and makes anew; channels and past programmes play through the hub as the account's player, counted against its limit; the outputs answer the server's own networks only until told otherwise ([outputs.md](outputs.md), D103).
- Xtream-compatible output: `player_api.php` (the account; live, film and series categories and lists; a film's and a series' details; the short guide and the day's table), `get.php` and `xmltv.php`, and the stream paths of live channels (`.ts` or `.m3u8`), films, episodes and past programmes, with Overscan's stable IDs. The serving side is written into the [Xtream notes](protocol/xtream-api-notes.md), and `conformance/xtream/` checks it with fictional fixtures. **In place:** each account's *Login* card turns on its players' Xtream login and shows the server's address; the API, `get.php` and `xmltv.php` answer as section 10 of the notes says, every stream playing through the hub as the account's player; what a switch, a token or a login let a player open stops when it no longer would, and so does what an account that has ended plays ([outputs.md](outputs.md), D104, D105).
- Several lineups and rules. A lineup can be added, as a copy of another, and each account picks one. Ordered rules match channels by source, group, name pattern, guide ID or quality tag, and include, exclude, rename, regroup, renumber, set a logo, map the guide or shift its times; they run in order after every refresh. The edits of D47 keep working, and an upgrade changes nothing a household sees. Import and export as one versioned YAML file. **In place:** the *Live TV* page shows and edits one lineup at a time, and copies, renames and removes lineups; each account's page chooses the one it sees, which keeps its favourites; a refresh adds new channels to every lineup (D106). Its *Rules* tab keeps each lineup's rules, which include, exclude, rename, regroup, renumber and set a logo, in order, after every refresh; D47's edits stay as they are and win over them (D107). Rules also give a channel another channel's guide, found by name, and move its guide's times, wherever the guide is read (D108). Its *Lineups* menu exports every lineup to one versioned YAML file, of what was changed by hand and the rules, and imports such a file as new lineups ([lineup-file.md](lineup-file.md), D112).
- Merged channels with failover: one lineup channel carries several streams in order, and the hub tries the next when one fails or its source is full. A backup stream picked by hand comes first. **In place:** each channel's panel on *Live TV* gives it up to five backups, of any source, which the hub tries in turn when the channel's own stream cannot start: its source is full, gives no address for it, or does not send it (D109). A rule merges the copies of a channel that sources list more than once, found by guide ID or by name without quality words: the first that devices see shows, and the others play as its backups (D113).
- Output profiles: passthrough TS, HLS, or a transcode preset such as 720p H.264, per account or device, on top of D73's transcodes and their cap. **In place:** each account's page, and each device on *Devices*, chooses how live channels reach it: as the source sends them, or made H.264 at up to 720p or 1080p by the hub's ffmpeg, within D73's number of transcodes at a time, on a connection of its own or from the shared tuner's buffer; HLS output stays in the backlog (D110).
- HDHomeRun emulation for Plex, Jellyfin and Emby Live TV (a stretch): last, and only if it is put in M6 (section 20, open question 6); otherwise it stays in the backlog. The address is entered by hand, and network discovery is optional. **Settled:** it waits in the backlog (section 22), as open question 6's answer has it.
- The milestone's hardening: the security checklist on what is new (credentials in addresses; their redaction in the log, the capture log and the support bundle; LAN-only outputs by default; token rotation; slowing down wrong passwords), docs, compatibility matrix entries from tests with players, and an upgrade test from v0.4.0. **In place:** the review in [`security.md`](security.md): messages reach every account's boxes, and the capture log and the support bundle keep less of what players send (D111); lineup files are measured before YAML's parser reads them (D112). [`compatibility.md`](compatibility.md) says how to connect VLC, Kodi, TiviMate and OTT Navigator to the outputs; what each does waits for tests with them.
*Done when:* TiviMate (an Xtream login) and Kodi (M3U and XMLTV) show the same curated lineup as the MAG, per-account limits hold, and a rule-based edit survives a source refresh. A household that adds no account and turns on no output sees nothing change.
*Status:* built, and released in v0.5.0 on 21 November 2026, before tests with players. Its pre-releases: accounts with logins and limits (v0.5.0-alpha.1), each account's playlist and guide (alpha.2), the Xtream login (alpha.3), several lineups (alpha.4), rules (alpha.5), rules for the guide (alpha.6), backups (alpha.7), output profiles (alpha.8), the hardening with lineup files (alpha.9), copies of a channel merged by a rule (alpha.10), the sources each account uses, with the admin's menus kept on the screen (alpha.11), and the candidate v0.5.0-rc.1, which added that a recording stops once its account no longer uses the channel's source. v0.5.0 is rc.1's code. Each pre-release is upgrade-tested from the one before, and v0.5.0 from v0.4.0 too. The compatibility matrix's entries for players wait for tests with them.

### M7: 1.0 (M)
Security review (an outside one if possible), complete docs, a promise that upgrades from here on keep data, packaging polish, the public name and trademark check if still open, v1.0.0. M7 adds no feature for households: what 1.0 promises is that what is there is safe, documented, installable and kept across upgrades (D115). Each phase ends with a pre-release of v1.0.0 (`v1.0.0-alpha.N`, then `-rc.N`), as M6's did with v0.5.0. In this order:
- M7's order and *Done when*, and what 1.0 ships and what waits until after it (D115, D116).
- Upgrades that keep data. [`upgrading.md`](upgrading.md) says what an upgrade keeps, from which versions it goes directly, and how to go back. The server backs up its database itself before it changes the schema. CI upgrades a database from every full release since v0.3.0: the old release makes a household's settings through its own APIs, and the new build must keep each of them, and must give the database the same schema as a new one. From then on, every migration comes with its own upgrade test, and none drops or rewrites what a household set up without carrying it over. **In place:** [`upgrading.md`](upgrading.md); a copy of the database in its `backups` folder before every change of its schema, of which the newest three are kept (D117); and CI's *Upgrades* job, which sets a household up with each full release since v0.3.0, and with the newest pre-release, and checks that this build keeps all of it, every row and the schema too, beside a test for each new migration (D118).
- The security review of the whole codebase, written up in [`security.md`](security.md): a threat model, who can reach what; section 11 point by point, and each earlier review's claims checked again; the known limits (refusing private addresses for a source, the admin's cookie behind a TLS proxy, the probe page's reports, local files as playlists) fixed, or kept with their reasons; every route checked by who may call it, by a test that walks the routers, with path traversal; a fuzz test for every parser of outside input; limits on what a request or a source can make Overscan hold or do; the dependencies and their licences; and a short pack for an outside reviewer. **In place:** [`security.md`](security.md)'s model with who can reach what, its known limits as of 1.0, a guide for an outside reviewer, the dependencies with their licences, and M7's review; the route table and its tests ([`testing.md`](testing.md)); fuzz tests for every parser of outside input; limits of time and size on requests; reverse proxies named in the configuration, which say who each client is (D119); the probe page's reports saved only while the configuration says so (D120); playlist files that must be regular files; and sources kept to public addresses (D121). **Settled:** no outside review could be arranged, so the project's own is the one there is, and Overscan is presented as made for the home network (D128).
- Complete docs: every doc read against the code; what a household needs to run Overscan without its developers, a guide by task and troubleshooting by symptom; the README for 1.0, `SECURITY.md`'s supported versions, `CONTRIBUTING.md`, and a code of conduct. **In place:** [`guide.md`](guide.md), each task and where it is done, and [`troubleshooting.md`](troubleshooting.md), by what one sees, with the messages; `SECURITY.md`'s supported versions (D122) and a code of conduct of the project's own (D123); the environment variables, settings, commands and labels that the docs name, checked against the code; the README's status for 1.0.
- Packaging polish: what 1.0 ships (D116); `install.sh` that upgrades, uninstalls and says clearly what it did; the systemd unit's sandbox reviewed; the commands' help, and messages for a configuration file that is wrong. **In place:** a Debian package beside each archive, which does what `install.sh` does and never removes data (D124); `install.sh --uninstall`, and `install.sh` refusing to install over the package; a CI job that installs, upgrades and removes both on a fresh Debian system with systemd; the unit's sandbox reviewed, with a system call filter that the same job tests with ffmpeg (D126); help that answers before the configuration is read, and a configuration file's mistakes named by their line and key, without its values (D125).
- Performance: the budgets of section 15 measured in a long soak with a large fictional catalogue; what misses one is fixed, or the budget changed with its reasons. **In place:** the soak test reads a guide of 480,000 programmes and a folder of 10,000 films and 500 series besides the 20,000 channels, and runs by hand for up to 330 minutes; the server hands back the memory that reading its sources used once they are stored. In a run of 330 minutes it idled at 37.7 MB and peaked at 73.6 MB under load, with 1.6% of one core on average and no stream or call failing ([`testing.md`](testing.md)): the budgets hold, unchanged.
- The name: the trademark check (D1) and the short consultation of section 17, prepared for the maintainer, who does them or waives them. **Settled:** the maintainer's search found no conflicting mark, and the name stays (D127).
- The release: v1.0.0-rc.N, upgrade-tested from v0.5.0, v0.4.0 and v0.3.0, then v1.0.0.
*Done when:* the review's findings are fixed, or written up in [`security.md`](security.md) as known limits; every doc says what the code does; CI shows that a database from every full release since v0.3.0 upgrades to 1.0 and keeps what the household set up; what 1.0 ships installs, upgrades and uninstalls cleanly on a fresh Debian system; the performance budgets hold in a long soak; the name's check is done, or waived by the maintainer; and v1.0.0 is published.
*Status:* done, and released in v1.0.0 on 22 November 2026. Its pre-releases: M7's plan (v1.0.0-alpha.1), upgrades that keep data (alpha.2), the security review (alpha.3), the docs (alpha.4) and the packaging (alpha.5); then the candidates: rc.1, which adds the long soak's results, and rc.2, which fits the admin's pages to wide screens, gives each account a page of its own, and builds the container image that v1.0.0 is the first to publish.

### M8: Playlists (M)
A household that runs several sources can make Overscan its only playlist manager (D133): it chooses what each source brings, and makes lineups of its own groups from any of them. Each phase ends with a pre-release of v1.1.0 (`v1.1.0-alpha.N`, then `-rc.N`), as M7's did with v1.0.0. What is new starts as Overscan behaved before, so an upgrade changes nothing a household sees (D115). In this order:
- M8's order and *Done when*, and the milestones after 1.0 (D132 to D134).
- What a source brings. A source reads every category, as before, or only the categories that the administrator ticks, live, films and series alike, with a choice for the categories that it adds later. The channels and titles of the other categories are not kept: no rows, no guide programmes and nothing to match. The source is read with the same requests as before and what it lists is filtered, so its provider sees no difference. **In place:** each source's *Categories* page, from its card on *Sources*, chooses for its live channels, films and series apart, with search, counts and ticks for what a filter shows; saving reads the source again; channels and titles that it stops bringing stay a week, as those that it stops listing do, *Left out* on *Live TV*; a new source can start with only the categories ticked after its first read (D135).
- Lineups of the household's own groups. A lineup can start empty, and then holds only what its groups take. A group takes categories of any source, picked from one list of every source's categories, and keeps up with them as sources change; channels can still be moved, renamed and hidden one at a time, and rules still apply (D47, D107). Merging the copies of a channel (D113) can be on from the start. Lineups that exist keep taking every category. A lineup's page says which accounts see it, and through which outputs. **In place:** *New lineup of your own groups* in the *Lineups* menu, with merging by guide or by name from the start; each group's *Categories…* page, one list of every source's live categories to tick; newcomers numbered after the lineup's highest number; channels that a lineup stops holding kept, without numbers, with their edits and favourites; the accounts that see a lineup, with their boxes, Stalker clients, playlist and login, on its pages; lineup files of version 2 (D136). A group, or the lineup for all its groups, takes texts out of its channels' names, puts their source's short name in front, and makes the channels with the same name one, with its own order of sources; its page previews both, and lineup files of version 6 hold them (D186).
- Numbers and order. A group can have a first number: its channels are numbered from it, and a channel that a source adds takes the next free number in its group. Numbers stay unique in a lineup, and numbers set by hand stay (D47). A group's channels can be sorted by name in natural order, so that 2 comes before 10. Find and replace for the names of groups, and of the shelves of films and series. A merged channel prefers the copies of the sources that the administrator puts first. **In place:** each group's *Numbers from…*, which numbers newcomers after the group's last and skips numbers that others hold; *Sort by name*; find and replace beside *Groups* on *Live TV* and *Shelves* on *Movies* and *Series*; a merge rule's *Sources to show first*; all in lineup files of version 2 (D137).
- Channel health, from what happens (D134). Channels whose streams failed to start when someone played them are listed, and can be hidden until one plays again. Each stream's resolution, codecs and dynamic range are noted as it passes through the hub and shown in the admin, and a merge can prefer the best copy. The *Overview* can stop a stream. **In place:** the *Channels that failed* page, reached from the *Overview*, with *Hide until it plays* for one or all; *Failed to start*, *Hidden until it plays* and the picture's resolution on *Live TV*, and the channel's panel's *Its stream*; each stream's details and *Stop* on the *Overview*; a merge rule's *The best picture seen*, in lineup files of version 2 (D138).
- The milestone's hardening: the security checklist on what is new, docs, and upgrade tests (D118). **In place:** [`security.md`](security.md)'s *The review in M8*; the lists of categories read up to 1 MiB through the API as on the page; a recording's stream called off rather than stopped; a stream's picture kept when a later read finds none; no past programmes carried over for channels that a source no longer brings; the support bundle's counts of what M8 added; the upgrade test's household with M8's settings; and M8's *Done when* walked through by a test ([`testing.md`](testing.md), *Upgrades*).
*Done when:* with fictional sources, a source set to three of its categories keeps only their channels and their programmes; a lineup started empty, with a group that takes categories of three sources, holds exactly their channels, and a channel that a source adds to one of them appears after a refresh, numbered after its group's last; numbers stay unique across the lineup; a merged channel plays the copy of the source put first, or the best copy seen; a lineup's page names the accounts and outputs that serve it, and its playlist and guide, its Xtream login, a box and a Stalker client show the same; and an upgrade changes nothing a household set up, as lineups keep taking every category and sources keep reading every category.
*Status:* done, and released in v1.1.0 on 23 November 2026, before tests on the box and with players. Its pre-releases: what a source brings (v1.1.0-alpha.1), lineups of the household's own groups (alpha.2), numbers and order (alpha.3), channel health from what happens (alpha.4); then the candidate, with the milestone's hardening (rc.1). v1.1.0 is rc.1's code. Its *Done when* is walked through by a test with every change ([`testing.md`](testing.md), *Upgrades*).

### M9: Guides and pictures (M)
Each phase ends with a pre-release of v1.2.0. In this order:
- Guides of their own: an XMLTV address or file, uploaded in the admin or on the server (D159), read on a schedule and streamed as a source's guide is (D51), keeping only the programmes of the channels that use it. A channel without programmes from its own source is matched by guide ID, then by name, a country tag choosing between names that tie; no looser likeness matches on its own. **In place:** the admin's *Guides* page and the API's `guides` paths add, change, read, put in order, turn on and off and remove guides, at an address or in a file on the server; each is read at once, then every 12 hours, keeping the programmes of only its channels that fill a channel; a channel that its own source gives no programme takes those of a guide's channel with its guide ID, else with its name, where a country tag in its name or group chooses between names that tie, and a tie that it cannot settle matches nothing; the matches follow the sources as they change; the programmes reach every reader of the guide, and a channel's archive stays its own source's (D139); the page lists each source's own guide first, with what it fills, *Read now* and its logos (D145).
- A channel's guide chosen by hand, from a list to search, with close names offered as suggestions to accept, a list of the channels still without a guide, and what is on now and next, to check a match. A choice by hand belongs to the source's channel, holds in every lineup and wins over rules, as hand edits do (D107). **In place:** *Guides* → *Channels and their guides* lists the channels without a guide, with suggestions to use, those matched by name alone, and those chosen by hand, each with what is on; a channel's page, also reached from its panel on *Live TV*, shows where its programmes come from, suggestions and a search, and chooses a guide's channel, another channel's guide, or none, or takes the choice back; the API's `channel-guides` and `guide-channels` paths do the same; a guide's channel chosen is read at once (D140).
- Logos: one set by hand or by a rule; else the source's, if it loads; else the guide's, if it loads; else the channel's name. A guide can be set to give its logos first. **In place:** a channel's panel on *Live TV* and the API set its logo by hand, an address or none, and say where its logo comes from; each guide of the household's own uses its icons where a channel's own is missing or does not load, before it, or never, and each source the same of its guide's, never at first; Overscan checks in the background whether the logos that channels choose between load, and never as devices ask; lineup files carry logos set by hand from version 3 (D141). Since v1.5.0, logo packs that the administrator uploads give channels logos too, matched by guide ID, by name and country, and by name alone in the countries ticked, and one setting says whether the provider's, the guides' or the packs' logos come first (D184); a channel's logo can be chosen from a pack by hand, channels without a logo are listed with close names to choose from, a logo that many of a provider's channels share can come last, and lineup files carry logos chosen from packs from version 5 (D185).
- Placeholder programmes for channels without a guide, off at first. **In place:** *Guides* → *Placeholder programmes*, and the admin API's `guide_placeholders`, give a channel a programme named after it in each half hour, hour, two hours or three hours, from the server's midnight, in which it has none, over the next two days; the box's page, the Stalker and Xtream APIs and the XMLTV guides show them, never as playing from an archive, and recordings, catch-up and search never see them (D142).
- Pictures for films and series from TMDB, with the administrator's own key (D88), for sources other than media servers and folders: where a title's picture is missing, does not load, or is a placeholder that many titles share. A title is found by the TMDB ID that its source gives, else by name and year. **In place:** the Settings page's *Pictures for providers' films and series*, off at first, and the admin API's `tmdb_pictures`; an Xtream server's or Stalker portal's film or series whose poster is missing, does not load for a device, or is shared by at least ten of its source's titles takes TMDB's poster, and its wide picture where it has none; titles are looked up by the TMDB ID that an Xtream server's details give, else by a cleaned name and year, in the background, after a server's list is read and every hour; a poster that loads again, or stops being shared, comes back (D143).
- Moving to other sources: a source's channels matched to those of other sources, by guide ID and then by name, for the administrator to confirm, after which the lineups' channels play from the new sources with their names, numbers, groups, backups, favourites, locks, repair and guides. For a household that changes provider, or that stops reading another manager's output. **In place:** *Sources* → a source's ⋯ → *Move its channels to other sources*, and the API's `sources/{id}/moves`, match a source's channels with those of the other sources chosen, list them ticked for the administrator to confirm, and move every lineup's entry of each ticked channel to its match, with its number, name, group, logo, locks, favourites, recordings and backups; the new channel's own entry goes, its favourites with the old one; repair and a guide chosen by hand follow; the old source stays without entries for what moved until it is deleted (D144).
- The milestone's hardening, with a soak that reads a large guide. **In place:** [`security.md`](security.md)'s *The review in M9*; the soak reads a guide of the household's own of 20,000 channels with a week of programmes and writes the XMLTV guide with placeholders, every week in CI, and its peaks are the kernel's high-water mark of the server's memory; a password's hash, and a written XMLTV guide, give their memory back at once; logos are checked as soon as the guides are read or matched; and M9's *Done when* walked through by tests ([`testing.md`](testing.md), *Soak test* and *Upgrades*).
*Done when:* an added guide fills the channels whose sources give none, by ID and by name, with no wrong match among fictional guides; a guide chosen by hand survives refreshes; logos follow the order above; placeholders show only where set; titles whose pictures are missing, broken or placeholders show TMDB's; a lineup moved from one source to two others keeps its numbers, groups and favourites; memory stays within the budgets of section 15 with a large guide; and an upgrade changes nothing.
*Status:* done, and released in v1.2.0 on 27 November 2026, before tests on the box and with players. Its pre-releases: guides of their own (v1.2.0-alpha.1), a channel's guide chosen by hand (alpha.2), logos (alpha.3), placeholder programmes (alpha.4), TMDB's pictures for providers' titles (alpha.5), moving to other sources (alpha.6); then the candidates, with the milestone's hardening (rc.1) and each source's own guide on the *Guides* page (rc.2, D145). v1.2.0 is rc.2's code. Its *Done when* is walked through by tests with every change ([`testing.md`](testing.md), *Upgrades*), and the soak's results with a large guide are in [`testing.md`](testing.md), *Baseline*.

### M10: Transcoding (L)
A household chooses what Overscan transcodes and how, for live TV and for films and series, and the server's graphics do the work where it has them (D146). Transcoding stays the exception (principle 5): nothing is transcoded until a device's profile asks for it, as since D110, or the administrator says so. Each phase ends with a pre-release of v1.3.0 (`v1.3.0-alpha.N`, then `-rc.N`), as M9's did with v1.2.0. What is new starts as Overscan behaved before: D110's three output profiles keep their names and what they do, D73's and D78's switches keep their meaning, and a household that sets nothing new sees no change (D115). In this order:
- M10's order and *Done when* (D146).
- Profiles and what is transcoded, for live TV, in software.
  - **Profiles** that the administrator makes, beside D110's three:
    - a codec, H.264 or HEVC;
    - a largest size: as the source sends it, or at most 1080, 720 or 576 lines, never larger than the source;
    - a quality, high, medium or low, with a highest bit rate if wanted;
    - a frame rate, kept steady: as the source sends it, which makes one picture of each field of an interlaced picture, or at most 30 a second, which makes one of each frame;
    - deinterlacing where the picture is interlaced, or never;
    - HDR made SDR where the picture is HDR. In software only films' transcodes do it, as D73's do, since it is too slow for live TV there; live TV gets it with the GPU;
    - the sound: AAC in stereo, as the source sends it, or Dolby Digital in up to 5.1.

    A profile's values are checked, and only checked values reach ffmpeg's arguments. Accounts and devices choose among them as they choose among D110's.
  - **What is transcoded.** Live TV as a whole, a lineup's group and a channel are each *as needed*, *always* with a profile, or *never*:
    - *As needed* is what Overscan does today: a device's own profile, else its account's.
    - *Always* transcodes a channel with its profile for devices that would get it as its source sends it. A device or an account whose own profile transcodes keeps that one, since it says what the device can take.
    - *Never* sends the channel as its source sends it, whatever a device's profile.

    The narrowest setting wins: a channel's, then its group's, then live TV's. A channel's setting belongs to the source's channel, as repair does (D57), so it holds in every lineup and through a move (D144). A group's belongs to its lineup, and lineup files carry it from version 4.
  - **Smoothness.** A transcode that cannot keep up with its stream stutters on the screen. The hub measures how fast each live transcode goes, as it does a film's (D73), and the log and the *Overview* say when one falls behind. Every transcode in software still counts against D73's number at a time.
  - **In place:** the *Transcoding* page, reached from *Settings*, and the admin API's `transcode-profiles` make, change and remove profiles, and set what is transcoded of live TV; a group's *Transcoding…* on *Live TV*, a channel's panel and the ticked channels' *More* set theirs, as the API's `transcode` does; accounts and devices can choose the profiles made; the hub picks each stream's profile from its channel, its group, live TV and its device, and a stream's speed, its profile and *Falls behind* show on the *Overview*; lineup files of version 4 carry a group's setting; the support bundle counts them (D147). As the source sends it, a frame rate keeps the source's timing; at most 30 a second is made steady.
- Hardware: VA-API on Intel and AMD graphics, for decoding, deinterlacing, scaling, mapping HDR to SDR and encoding, all on the GPU. It encodes in low-power mode where the hardware encodes only so, and at a constant quality where the hardware cannot keep to a bit rate.
  - **The test at start.** With clips that ffmpeg makes, and never a channel, the server finds which codecs the GPU decodes and encodes, how it keeps to a bit rate, and which filters it has. The Settings page and the support bundle say what it found, and a server without a GPU says so.
  - Overscan uses the GPU for what passed, and a switch on the Settings page stops it. Hardware transcodes have a number at a time of their own, 2 at first.
  - **Fallbacks.** A stream that finds the GPU full, or whose transcode fails to start on it, is transcoded in software where D73's number allows, and is otherwise sent as its source sends it; the log says why. A stream whose decoding fails on the GPU part way starts again, once, with software decoding and the GPU's encoder.
  - NVIDIA comes later (section 22).
  - **In place:** the test runs in the background at start, with ffmpeg's test pattern and clips that ffmpeg makes in software, and again on *Test again*, `POST /graphics/test` or `overscan gpu`; the *Graphics* card on the *Transcoding* page, `GET /graphics`, the support bundle's `graphics.txt` and the log say what it found, step by step; `gpu` in the configuration file chooses the render device, `auto` at first, or `off`; the card's number at a time is `gpu_transcodes` in the settings, 0 for none. Profiles are made on the graphics as far as they go: decoded there where they decode the codec that the channel last showed, filtered there where they deinterlace and scale, a live HDR10 picture mapped to SDR where they can, and kept to a bit rate where they can, or else at a constant quality. The *Overview* marks a transcode on them (D148).
- Packaging: a choice that lets the service reach the GPU, which the unit's sandbox hides (`PrivateDevices`).
  - An `install.sh` option, and a documented step for the Debian package, add a drop-in that gives the service the render device and its group.
  - Debian's VA drivers are suggestions of the package, never dependencies.
  - The image holds Debian's free VA drivers, and `compose.yaml` and [`install-docker.md`](install-docker.md) show how to pass `/dev/dri` with the render group.
  - [`install-lxc.md`](install-lxc.md) passes `/dev/dri/renderD128` through to the container on Proxmox.
  - CI installs the choice and checks that the service starts with it and that ffmpeg runs in its sandbox, as it checks the sandbox without it (D126). A server without a GPU keeps today's sandbox.
  - **In place:** the drop-in `overscan-gpu.conf` (`PrivateDevices=no`, `DevicePolicy=closed`, `DeviceAllow=char-drm rw`, `SupplementaryGroups=render`); `install.sh --gpu` and `--no-gpu`; the Debian package's `/usr/share/overscan/gpu.conf`, its suggested drivers, and the steps in [`transcoding.md`](transcoding.md); the image's drivers and `compose.yaml`'s lines; [`install-lxc.md`](install-lxc.md)'s *Graphics*; and CI's checks of each (D149).
- Films and series through the same profiles and hardware. All films and series, a shelf and a title are each *as needed*, *always* with a profile, or *never*, and the narrowest setting wins:
  - *As needed* is D73's plan from the box's playback check, with the GPU where the server has one.
  - *Always* transcodes a title that a box would play as it is.
  - *Never* sends its video as it is. D68's conversion of sound still follows its own switch (D78).

  A Jellyfin server's own transcoder (D71) stays as D78 says.
  - **In place:** *Settings* → *Transcoding* → *Films and series*, *Convert* in a shelf's settings, in a title's panel and in the bar of ticked titles; the API's `vod_transcode`, and `transcode` on shelves and titles, with `set_by` in the titles' lists (schema 54); *always* through D73's path, on the graphics or in software, with the profile's sound as far as the box plays it; D73's own transcodes on the graphics where they make H.264; and the support bundle's counts (D150).
  - **Changed after rc.1** (D151): *always* reaches players of the Xtream output and Stalker clients too, transcoded at a constant rate so that they seek in it by bytes; *never* no longer stops a Jellyfin server's own transcoder.
- The milestone's hardening:
  - the security checklist on what is new: profiles' values on ffmpeg's command line, the device's path, and the sandbox's drop-in;
  - docs, and upgrade tests with M10's settings;
  - a test that walks the *Done when*;
  - a soak that transcodes: in software at a small size in CI, and with the GPU on a machine that has one. Each kind of transcode's memory, processor and speed is measured and written in [`testing.md`](testing.md).

  **In place:** [`security.md`](security.md)'s *The review in M10*; `TestTranscodingDoneWhen`, which walks the *Done when* with ffmpeg's clips through every output, and names the tests that walk the rest; the upgrade test's household with every M10 setting; the soak's `-transcode`, with ffmpeg's own memory and processor measured, as a weekly job of the *Soak* workflow; the measures of each kind of transcode in software in [`testing.md`](testing.md), *Baseline*; and the image's size, as the image check prints it. The measures on the graphics come from the maintainer's server with Intel graphics.

  Then v1.3.0-rc.N. v1.3.0 was not published (D152), nor was v1.4.0: M10 goes into a full release with M11 and M12, as v1.5.0 (D160).

*Done when*, with fictional sources and clips that ffmpeg makes:
- a household that sets nothing new gets every stream as before;
- a channel set to *always* with a profile reaches a device that takes channels as their sources send them in that profile's codec and size; a device whose own profile transcodes keeps its profile; and a channel set to *never* reaches every device as its source sends it;
- a channel's setting wins over its group's, and a group's over live TV's, in every output;
- a film set to *always* plays transcoded, and a title set to *never* plays as it is;
- each profile's ffmpeg arguments, in software and with VA-API, and each fallback, are as written;
- a server without a GPU says so and transcodes in software;
- on a server with Intel graphics, the test at start finds what the GPU does; a live channel and a film are transcoded on it and keep up with their streams; and a full or failing GPU gives way to software, or to the source as sent;
- the packaging's choice lets the service reach the GPU, and without it the sandbox is as before;
- no transcode takes a connection to a source that its stream would not take, or goes past its number at a time;
- memory stays within section 15's budgets, with each kind of transcode's ffmpeg measured and written down;
- and an upgrade changes nothing.

*Status:* planned in detail (D146). Its first phase, profiles and what is transcoded for live TV in software, is in place (v1.3.0-alpha.1), and so are its second, the graphics through VA-API (v1.3.0-alpha.2), its third, the packaging that lets the service reach them (v1.3.0-alpha.3), its fourth, films and series (v1.3.0-alpha.4), and its hardening, in the candidate v1.3.0-rc.1; rc.2 adds films set always for players and Stalker clients (D151). v1.3.0 was not published, and every pre-release of 1.4 holds M10 (D152). It is released with M11 and M12 in v1.5.0 (D160).

### M11: HLS output (M)
Players that ask for HLS get it from the hub, for live channels as their sources send them and as transcodes, and the HLS players of a channel share one connection to its source (D153). It replaces D110's line that HLS output waits in the backlog. Films and episodes stay on D151's MPEG-TS at a constant rate, in which players already seek by bytes; HLS for them waits in the backlog until a player needs it. Boxes and Stalker clients stay on MPEG-TS. Each phase ends with a pre-release of v1.4.0 (`v1.4.0-alpha.N`, then `-rc.N`). v1.3.0 was not published, so every build of 1.4 holds all of M10, and v1.4.0 is the first full release with M10 and M11 (D152). What is new starts off: until an account's *HLS for players* is turned on, its players get what they got before, and the Xtream output's `ts`, its `.m3u8` for channels whose sources send HLS, and the playlist's links stay as they are (D115). In this order:
- M11's order and *Done when* (D152, D153).
- Live channels as HLS, as their sources send them.
  - **Who gets it.** Each account has *HLS for players*, off at first. With it on:
    - the Xtream login's `allowed_output_formats` offers `m3u8` after `ts`;
    - `/live/<user>/<pass>/<id>.m3u8` plays every channel as HLS;
    - `get.php` with `output=m3u8`, and the account's own playlist with `?output=m3u8`, give `.m3u8` links.

    With it off, all of this is as before. Boxes, Stalker clients, past programmes and radio stations stay on MPEG-TS.
  - **One connection a channel.** A channel's HLS is cut from its one stream as the shared tuner reads it (D93): after the repeat filter and repair, into the buffer on disk that every reader of the channel shares. Its HLS players share that one connection even while the shared tuner is off for screens, and the switch's text says so. While the shared tuner is on, the channel's MPEG-TS screens share it too. The connection ends when the last player stops asking, after a grace, as a box's does. A channel whose source sends HLS keeps today's relay of the source's playlist (D61, D104), one session for each player, as its MPEG-TS stream has, since the shared tuner does not carry such a source.
  - **Segments.** Overscan cuts the stream itself, at keyframes, without ffmpeg and without re-encoding:
    - a segment ends at the first keyframe at least 4 s after it starts, so a source's segments vary with where it puts its keyframes;
    - the playlist's target duration comes from the first segments, between 4 and 10 s, and a segment that reaches it without a keyframe ends there;
    - each segment starts with the stream's PAT and PMT;
    - segments are stretches of the buffer on disk, so they cost the server no memory;
    - the playlist lists the last six segments, about 24 s, and the buffer keeps each for as long again after it leaves the playlist (RFC 8216, section 6.2.2);
    - a player's first playlist waits until the channel has its first two segments.
  - **Addresses and sessions.** A player's `.m3u8` at an output's address is answered with a playlist of one rendition. It points to a session of the player's own, under `/live/<token>/`, which holds its playlist and its segments.
    - The token is the hub's, signed and bound to the player's account (D103, D104), and names no source.
    - The session lasts while the player asks for its playlist or its segments, and ends 30 s after it stops.
    - It counts as one stream against the account's limit (D102), and a player that changes channel replaces its own session at a full source or account (D36).
  - **In place:** each account's *HLS for players* on its page, `hls` in the admin API's `outputs` (schema 55); the Xtream login's `m3u8`, its `.m3u8` addresses and `get.php`'s `output=m3u8`, and the playlist's `?output=m3u8` with `<entry>.m3u8` addresses; the hub's playlist of renditions, its sessions' media playlists and segments under `/live/<token>/`, cut by `internal/hlscut` from the shared tuner's buffer; a radio station, a channel whose source sends HLS and one transcoded for the player playing as before at `.m3u8`; *As HLS* on the *Overview*; and the support bundle's count (D154).
- HLS of live transcodes. A channel that its setting (D147), or the player's account's *Live streams* profile (D110), transcodes is HLS of one transcode for each channel and profile, shared by every player that gets that profile.
  - It runs on the graphics or in software, within their numbers at a time (D148), and counts once against them however many players watch.
  - Its segments are 4 s, since a transcode starts a picture every 2 s.
  - A transcode that cannot start gives the channel's players its HLS as its source sends it, as MPEG-TS screens get the stream as sent.
  - One rendition for each stream: an adaptive ladder of several transcodes of a channel stays in the backlog.
  - **In place:** a player's HLS of a channel that the hub transcodes for it is cut from one transcode for each channel and profile, which runs as a session of its own from the shared tuner's buffer into a buffer of its own, counts once against the numbers at a time, and ends with its last player; a channel that cannot be transcoded now plays as HLS as sent; the *Overview* shows each such player's HLS as transcoded (D155).
- The milestone's hardening:
  - the security checklist on what is new: the playlist's and the segments' addresses, tokens and sessions, and what a player can make the hub keep;
  - docs, upgrade tests with M11's settings, and a test that walks the *Done when*;
  - a soak that serves HLS, with the server's memory, the disk that segments take and the processor measured and written in [`testing.md`](testing.md).
  - **In place:** the review in [`security.md`](security.md), after which the tokens of HLS that the hub stopped, and those that an output gave the stopped players, start nothing again while they are valid; `TestCutHLSStopped`, with forged and changed tokens; the walk of the *Done when*, to the end of the sessions and their buffers; the soak's `-hls`, which the *Soak* workflow's job of transcodes runs with two players; and the measures in [`testing.md`](testing.md), *For 1.4*.

  Then v1.4.0-rc.N, whose steps test M10's essentials too. v1.4.0 was not published: M10 and M11 go into a full release with M12, as v1.5.0 (D160).

*Done when*, with fictional sources and clips that ffmpeg makes:
- an account whose *HLS for players* is off gets every stream as before, through every output;
- with it on, a channel whose source sends MPEG-TS plays as HLS in a player that reads the playlist (ffmpeg stands in for one), from segments that start at keyframes with the PAT and the PMT, in a playlist that keeps to RFC 8216's rules for live playlists;
- several players of one channel's HLS take one connection to its source, and so do its MPEG-TS screens while the shared tuner is on; it ends once the last of them stops; and no channel takes more connections than its source allows;
- a channel transcoded always reaches HLS players in its profile, through one transcode for all of them;
- no playlist or segment address shows a source's address or login; a session's token works only for its own account and ends with its session; and a player that stops asking leaves no connection or segments behind;
- memory stays within section 15's budgets, with the disk that segments take measured and written down;
- and an upgrade changes nothing.

*Status:* planned in detail (D153). Its first phase, live channels as HLS as their sources send them, is in place (v1.4.0-alpha.1), and so is its second, HLS of live transcodes (v1.4.0-alpha.2), and its hardening, in the candidate v1.4.0-rc.1. The candidate v1.4.0-rc.2 adds a fix: the *Sources* page takes a playlist file to upload, which its words had seemed to offer (D156); rc.3 does the same for the *Guides* page (D159). v1.4.0 was not published: M11 is released with M10 and M12 in v1.5.0, and every pre-release of 1.5 holds both (D160).

### M12: Channels of the household's own (L)
A household makes channels of its own from its libraries: each plays the films and series picked for it around the clock, with a guide, on every screen, as a channel from a source does (D157). Each phase ends with a pre-release of v1.5.0 (`v1.5.0-alpha.N`, then `-rc.N`), which holds all of M10 and M11 too: v1.5.0 is the first full release with the three (D160). A household that makes no channel sees no change (D115). In this order:
- M12's order and *Done when* (D157, D158).
- A channel that plays what is picked, in order.
  - **The channel.** The administrator makes it with a name, a logo, the number that it would like, a transcoding profile (D147) and a frame rate (D161). The household's channels belong to a source of Overscan's own, so lineups, rules, accounts, locks and every output treat them as they treat any source's channels.
  - **What it plays.** Shelves, series, seasons, and single films and episodes of the Jellyfin and Plex servers and the folders that are sources (D66, D67, D72), in the order listed, and then from the top again. The films and series of Xtream servers and Stalker portals cannot be picked: each would hold one of its provider's connections for as long as the channel is watched (D36).
  - **A clock.** From the time a channel starts, each programme follows the one before it, whether anyone watches or not. So its list and the lengths of its files settle what is on at any moment, and a screen that tunes in gets that programme at the place it has reached. Media servers give each file's length. A folder's files are measured with ffprobe in the background, and one whose length is not known yet waits its turn.
  - **Only while someone watches.** The first screen starts a channel's stream, and it ends after the last one leaves, as a channel's connection does. While it plays, one ffmpeg at a time makes it from the file of the programme that is on, with the channel's profile, in software or on the graphics (D148). It counts once against their numbers at a time, however many screens watch, and a channel that finds them full does not start, and says so. Its screens all read one buffer, as a shared tuner's do (D93), whatever the shared tuner's switch says, and its HLS is cut from that buffer (D154). Each file is read as a film's is (D68), so a media server's file counts as one stream of its source.
  - **One stream.** A channel's picture keeps one size and one frame rate, and its sound one layout, through every programme: a smaller picture is set in black bars. Where one file ends and the next begins, the hub joins what ffmpeg makes of each into one MPEG-TS stream whose clock and counters run on, so that a box or a player plays through the join.
  - **The card.** When a file cannot be read, or a channel has nothing to play, the channel shows its card for that time: its logo on a plain ground, without sound, made by ffmpeg.
- The guide, and a schedule that keeps its place.
  - Each channel's programmes are laid out for the days ahead and kept: a film's name, or a series' name with the episode's season, number and name; its plot; and its picture, where a guide carries one. Boxes, Stalker clients, the Xtream output and the XMLTV guides read them as they read any channel's.
  - A restart or an upgrade moves nothing. A change to what a channel plays, or to its libraries, lays the schedule out again from the end of the programme that is on. What the guide showed of the past stays as it was.
- Orders, and blocks by time of day.
  - **Orders.** A list plays in the order listed; shuffled, with every item once before any comes again; or with its shows mixed, each show's episodes in their own order. A shuffle is kept, so a restart does not make another.
  - **Blocks.** A channel's week can hold blocks, each with its days, the time it starts, and a list and an order of its own: cartoons in the morning, films at night. Outside its blocks a channel plays its main list. A block starts when the programme that plays at its time has ended. Where the administrator says so, it starts on time instead: the last programme before it is then one that ends by its time, and what is left until then is filled, as below. Each list goes on from where it stopped the last time.
- Filler, and the channel's mark.
  - **Filler.** Short clips, such as idents and trailers, picked as programmes are. A channel can play a number of them between programmes; fill the time before a block that starts on time; and start each programme on the next quarter, half or full hour. Whole clips play while they fit, then the card. Filler is never in the guide: a programme's entry lasts until the next programme starts.
  - **The mark.** A channel can show its logo, or another picture, in a corner of its picture, at a size and an opacity that the administrator chooses, on its programmes and, if wanted, on its filler. It is drawn on the graphics where the test at start finds that they can (D148), else in software.
- Starting over, and past programmes. A programme that is on can be started over, and one that has ended played, from its file, for as many days back as the channel says, wherever a channel's archive shows today (D81): the box's page, Stalker clients and the outputs. Each plays as a transcode of its own, from a time, within the numbers at a time.
- The milestone's hardening:
  - the security checklist on what is new: what reaches ffmpeg's command line, the files and addresses that it reads, the mark's picture, and what a player can make the server run;
  - docs, upgrade tests with M12's settings, and a test that walks the *Done when*;
  - a soak that plays a channel through many joins, with boxes and HLS players, in which the stream's clock, the server's memory, and ffmpeg's memory and processor are measured and written in [`testing.md`](testing.md).

  Then v1.5.0-rc.N, whose steps test M10's and M11's essentials too, and v1.5.0 on the maintainer's word.

*Done when*, with fictional libraries and clips that ffmpeg makes:
- a household that makes no channel gets everything as before, and an upgrade changes nothing;
- a channel of a series and three films, from a media server and a folder, plays as one MPEG-TS stream through its joins, with a clock that never goes back and a picture and a sound that keep their form, on a box, in a Stalker client, through the playlist and the Xtream login, and as HLS;
- a screen that tunes in gets the programme that the guide names for that moment, at the place it has reached;
- the guide has every programme's name, episode and plot, without gaps, in each output;
- nothing runs while nobody watches; the screens of a channel share one transcode and one read of its file; and no channel takes a transcode past the numbers at a time, or a stream of a media server past its limit;
- a shuffled list plays every item once before any comes again, a mixed one keeps each show's episodes in order, and a restart keeps both;
- a block takes over when the programme before it ends, or on time, as set;
- filler plays between programmes, and before a programme that starts on the hour, as set, and never shows in the guide;
- the mark shows on the picture where it is set;
- a programme starts over, and a past one plays, from its file;
- a file that cannot be read gives the card for its time, and the channel goes on;
- and memory stays within section 15's budgets, with a channel's ffmpeg measured and written down.

*Status:* planned in detail (D157, D158). Its first phase, a channel that plays what is picked, in order, is in place (v1.5.0-alpha.1, D161), and so are its second, the guide and a schedule that keeps its place (v1.5.0-alpha.2, D162), and its third, orders and blocks by time of day (v1.5.0-alpha.4, D163). v1.5.0-alpha.3 fixes what was built of M10, M11 and M12 before it. The fixes of the audits, the posters and the logo packs followed, to v1.5.0-alpha.12. v1.5.0 was not published: what is in place goes into v2.0.0, and the phases that are left come after it (D202).

### M13: The admin's second look (L), ending in v2.0.0
The admin is arranged by what a household has and who gets it, not by how Overscan is built, and does what its pages could only point at before (D187).

- **A look of its own,** after a TV listing: seven tabs along the top, plain pages, and channels, films and people as lists with what is open of them beside the list (D187).
- **Seven tabs:** *Home*, with what needs the household and what is on (D189); *Channels*, a playlist at a time (D188); *Library* (D192); *Recordings*; *People*, with their devices and apps (D190); *Sources*, with the guides and the logo packs (D191); and *Settings*.
- **What is new in them:**
  - names and failover for each category of a playlist (D186);
  - a TV guide that records a programme (D193), every week or as a whole series (D194);
  - one search from every page (D195);
  - what a rule would do, before it is saved (D196);
  - *Undo* for a change to many at once (D197);
  - backups made, scheduled, downloaded and put back (D198);
  - old recordings that make room for new ones (D199);
  - first steps on a new server (D200);
  - and *Watch here*, a channel or a film in the page (D201).

*Done when:*
- a household upgraded from v1.2.0 or from a pre-release since finds everything that it set up, and each of the admin's old addresses leads to where that page went;
- each page works with a keyboard, on a phone, in the light and in the dark, and without a script wherever a form can do its work;
- a new server gets from its password to a channel on a TV by what *Home* says alone;
- a change to many channels, categories, rules or titles can be taken back;
- and the box's page, the Stalker API, the outputs and the admin API answer as before, with additions.

*Status:* built; its pre-releases are `v2.0.0-alpha.N`.

---

## 15. Testing and quality

| Layer | Approach |
|---|---|
| Unit | Standard `go test`, table-driven. |
| Adapters | Fictional recorded fixtures and mock upstream servers; no real provider data. A Jellyfin container with generated clips for the Jellyfin adapter. |
| Conformance | Black-box suite run over HTTP against any build. Seeded from the fictional fixtures and scenarios of an existing client's test suite (sign-in as a MAG, device details, login portals, blocked and unknown boxes, paged lists, token lapse and re-handshake, no-link reasons, guide per channel, past days, archive, watchdog timing, date formats, library paging, seasons and episodes, movie and episode links). An Xtream suite joins in M6. |
| Interop | The reference client from M1; StbEmu with a MAG322 profile for the MAG UI; OTT Navigator and TiviMate for the Stalker API in M5; Xtream and M3U players in M6. |
| Real device | A manual checklist in [`testing.md`](testing.md) for the MAG322w1. |
| Media | ffmpeg tests with generated clips (lavfi test sources), never copyrighted media. |
| Soak | 24-hour runs with N simulated sessions on the LXC or a self-hosted runner, not in hosted CI; record RAM and CPU; fail on regressions. CI runs a 10-minute version. |
| Upgrades | CI upgrades a household from every full release since v0.3.0, and from the newest pre-release, with every change, and each new migration has its own upgrade test (D118). From v0.1 to v0.5, each release was upgrade-tested by hand from the one before. |
| Security | Parser fuzzing, dependency scanning, an auth and path-traversal test set. |

### Performance budgets (targets to validate)

- Idle: under about 60 MB RSS.
- Large catalog (tens of thousands of channels and titles): under about 150 MB RSS. A source at the most that Overscan keeps of one, 200,000 channels (D205), takes more while it is read and while a box loads it, as [`testing.md`](testing.md) measures: give such a server 1 GB.
- Proxying a few streams: a few percent of one core.
- Setting `GOMEMLIMIT` as a guard. **In place:** `memory_limit` in the configuration file (D167), off by default.
- Transcoding: each transcode is an ffmpeg process beside the server, outside its own budget but on the household's machine. M10 measures the memory, processor and speed of each kind, in software and on a GPU, and writes them in [`testing.md`](testing.md) (D146).
- HLS output: segments are stretches of a channel's buffer on disk, not copies in memory, so the server's own memory grows only by a short list of segments for each channel. M11 measures that memory and the disk that segments take, and writes them in [`testing.md`](testing.md) (D153).
- MAG UI: see section 9.

---

## 16. Deployment (Proxmox LXC)

- **Container:** Debian, unprivileged, about 1 vCPU and 512 MB to 1 GB RAM without transcoding; more with software transcoding.
- **Network:** static IP or DHCP reservation, same network as the MAG. Time synchronized (guide times depend on it).
- **Install:** the binary, ffmpeg from the distribution, a systemd unit, config in `/etc/overscan/`, data in `/var/lib/overscan/`.
- **Ports:** 8080 by default (above 1024 so an unprivileged container needs nothing extra); a reverse proxy can add 80 and TLS.
- **Hardware acceleration (optional):** pass `/dev/dri` through to the container.
- **Media:** bind-mount host folders read-only.
- **Backups:** container snapshots plus the SQLite online backup; the key file stored separately.
- **MAG setup:** in *System settings → Servers → Portals*, set a portal URL to `http://<server>:8080/c/`, as Infomir's [External portal loading](https://wiki.infomir.eu/eng/set-top-box/stb-linux-webkit/embedded-portal/external-portal-loading) page describes (menu names can differ between firmware versions). With two portals set, the box asks which one to load at start, so Overscan can sit beside an existing portal; multi-portal mode keeps up to eight, with a default that loads after a delay. On first load the box shows a pairing code to approve in the admin.
- **Docker:** a compose file for other setups. **In place:** each release archive holds a `Dockerfile` and a `compose.yaml` that build an image from its binary, on Debian's slim image with ffmpeg ([`install-docker.md`](install-docker.md)); from 1.0, full releases publish the same image on `ghcr.io` (D131).

---

## 17. Legal, licensing, clean room

*This section is a plan, not legal advice. A short consultation before a public release is sensible.*

- **Licence (decided):** AGPL-3.0-or-later for the server and web code. The protocol notes (`docs/protocol/`), the conformance suite with its fixtures (`conformance/`) and the logo (`docs/logo/`) are Apache-2.0, so other implementers and clients can reuse them. Every file carries an SPDX identifier.
- **Contributions:** DCO sign-off on every commit, checked in CI from M1; no CLA.
- **Clean-room policy** (`docs/clean-room.md`):
  - *Allowed references:* Infomir's public documentation (the wiki, the JS API and REST references, published example portals), community documentation, open-source clients and servers under their licences (including the maintainer's own client), and redacted traffic from your own devices talking to your own server or to portals you are entitled to use.
  - *Not allowed:* leaked or third-party copies of proprietary server source, firmware extraction, or code derived from them. Contributors who have read such code disclose it and stay off the protocol modules.
  - *Old Stalker Middleware source:* copies survive in forks of a GitHub repository whose original now holds only a README. Some describe the code as open source, but it shows no licence, so treat it as proprietary under this policy.
  - *Provenance:* each protocol behavior notes where it came from.
- **Trademarks:** "Stalker", "Ministra", "MAG" and "Infomir" are used only to say what we are compatible with. They do not appear in the project name, logo or UI branding, and the UI does not imitate Infomir's design.
- **Third parties:** respect the terms of Jellyfin, Plex, TMDB and others; no bundled artwork or content.
- **Content and circumvention:** no features whose main purpose is to defeat provider limits, DRM or geo-restrictions. Documentation tells users to follow their provider's terms.
- **Hub stage:** the Xtream-compatible output serves the server's own users, and "Xtream" is named only to say what Overscan is compatible with. Overscan ships no reseller features (credits, sub-resellers, selling lines), and its docs say so plainly, because Xtream-style panels are widely associated with unlicensed resale.

---

## 18. Observability and diagnostics

- Structured, redacted logs; levels per component.
- `/healthz`. A Prometheus-format `/metrics` (active streams, upstream errors, memory) waits until after 1.0, with the backlog's dashboards (D116).
- Per-device request log in the admin.
- Per-account activity: who is watching what, on which device, from which source.
- Capture log of unknown requests.
- A redacted support bundle that users can attach to bug reports. **In place:** offered on the admin's *Settings* page (M2, D59).
- A channel check, `overscan debug channel` (in place since 0.0.8): what a channel's source answers and what a player gets through the hub, with the stream's clock and lost packets, in a report without addresses. The admin can offer the same later.

---

## 19. Risks and mitigations

| Risk | Mitigation |
|---|---|
| The MAG322w1's old browser and weak CPU make the UI slow. | The probe page mapped the browser (ES5, CSS of Safari 7 and 8); plain DOM, performance rules, real-device checklist. |
| TypeScript no longer emits ES5 (deprecated in 6.0, removed in 7.0). | TypeScript for type checks only; Babel or SWC for ES5 output; an ES5 parse guard (section 9). |
| Stalker clients differ from the protocol notes. | Conformance suite, compatibility matrix, lenient parsing, capture log. |
| The reference client was only tested against fakes. | Treat the notes as a hypothesis; verify with the box and the reference client early. |
| Providers restrict sharing or change behavior. | Enforce connection limits, report honest errors, no evasion features. |
| Providers throttle or ban clients that crawl their catalogs. | Mirror only cheap data, fetch movies and series on demand, per-source request limits and backoff. |
| Upstream URLs or tokens leak to devices. | Proxy by default, artwork served by Overscan, redaction in logs. |
| Transcoding load is higher than expected. | Prefer redirect and remux, measured capability profiles, the media server's transcoder for library items, optional hardware acceleration. |
| Plex or Jellyfin APIs change. | Isolated adapters, version checks, adapter tests. |
| Legal or trademark objections. | Clean-room policy, nominative use of names, review before public release. |
| Scope creep. | Milestone gates, a release at the end of M2, the hub stage after households, the backlog below. |
| The hub stage overlaps mature tools (Dispatcharr, m3u-editor). | Keep the MAG and Stalker side as the core; grow the hub only where households need it, within the budgets (D133); keep reading other tools' output (principle 8). |
| Boxes or players stumble where a channel of the household's own goes from one file to the next. | One form of picture and sound for each channel, and a clock and counters that run on through the join (D158); tests that play through joins as a player would; a soak over many joins; tests on a real box. |
| The hub stage drifts toward a reseller panel. | Household scope and the non-goals hold; no credits or reseller features. |
| Firmware updates for the box stop (2.20.16 was built in August 2026). | Generic protocol, other Stalker clients on other devices. |
| Long-running memory growth. | Soak tests, memory limit, streaming parsers. |
| One maintainer. | Documentation, tests, small modules. |

---

## 20. Decisions and open questions

The reasons behind each decision are in [`decisions.md`](decisions.md).

**Decided**

- Name: Overscan.
- Language: Go (Rust stays an option behind clean seams).
- Go module path: `overscan.gureet.ca`.
- Storage: SQLite through ncruces/go-sqlite3, with migrations embedded in the binary.
- Sources live in the database, with their addresses and credentials, and the channels' stream addresses, encrypted under a key file kept outside it; a source in the configuration file is imported once (D46, which revisits D35).
- Target: a Proxmox LXC, MAG322w1 first.
- Scope: household first.
- Licence: AGPL-3.0-or-later for code; Apache-2.0 for `docs/protocol/`, `conformance/` and the logo; DCO sign-off on every commit, checked in CI from M1.
- MAG UI: one `rem`-scaled layout on a 1280×720 reference grid, measured at the box's graphics resolution: 1280×720 on the MAG322w1, which offers nothing higher. Themes change its look, not its layout (D41).
- MAG UI language: TypeScript for type checks, ES5 emitted by Babel or SWC, with an ES5 build guard, Autoprefixer for CSS and no polyfills.
- The probe page came first in M1, and its results settled the UI toolchain.
- A device API for the MAG UI; the Stalker API stays a compatibility surface for third-party clients.
- Accounts in the first schema (one household account by default); devices and profiles belong to accounts.
- Proxy by default; redirect only for sources whose URLs carry no secrets.
- Link tokens start sessions; sessions carry seeks, reconnects and segments.
- Mirror cheap data; fetch movies and series on demand with caching.
- New devices wait in a pending list for approval (with a pairing code and a device secret for the MAG UI); auto-registration off by default.
- The MAG UI keeps its device secret in a cookie, with a copy in a file saved with `gSTB.SaveUserData` (D38), and pairs by a code shown on the box; the Stalker API refuses a paired box's MAC (D39).
- Milestones: v0.1 at the end of M2, a hardening pass in every milestone, M6 is the household IPTV hub, M7 is 1.0.
- Library order: Jellyfin, then local files, then Plex.
- M3U/XMLTV and Xtream output in M6, with an admin-only debug playlist in M1.
- Ministra-style management REST is in the backlog.
- Copies of the old Stalker Middleware source are off-limits under the clean-room policy.
- Optional TMDB metadata: in M4, with the administrator's own key (D88).
- Repository: public on GitHub (D80); v0.1.0 was a private release (D49).
- Logo: option C, "Bleed" (a disc cropped by a screen frame, with the cropped part ghosted out), in ink, paper and teal. Apache-2.0.
- Admin sign-in: one administrator, an argon2id password set on the server, sessions in the database, and the portal's address unless `admin_listen` names another (D44).
- Lineups and packages are one concept: the lineup says what an account sees (D45).
- Lineup edits survive refreshes, and numbers that the administrator sets are pinned (D47).
- The upstream Stalker adapter comes in M3; M2 brings Xtream (D48).
- Xtream sources are read through the API, with their login sealed, and their stream addresses are made at play time (D50).
- Each source's guide is read into the database a generation at a time, and matched to its channels by guide ID, then by name (D51).
- Films and series are read from a source when a device first asks for them, and kept in the database; details and episodes when a title is opened (D63).
- Films and episodes play through the hub, which passes on range requests (D64).
- How far the household got into a film or an episode belonged to its account until profiles came (D65); it belongs to the profile watching (D94).
- The Stalker API serves series in a `series` module of their own, a series' seasons read when a client opens it (D74), and Stalker clients play films and episodes as they are (D75).
- An upstream Stalker portal is a source of live channels and guides, read as the box that the provider registered, in one session that its streams keep alive (D76).
- A Stalker portal's films and series are read a page at a time as devices browse them, each of its categories a shelf of its own (D77), and the categories picked for players are read in the background, so that players get them too (D204).
- Shared-tuner mode: one connection to a source serves every screen on a channel, behind a setting that starts off (D93).
- Profiles keep favourites and resume points; the first takes what the account kept, and a box switches between them, with a profile's PIN if it has one (D94).
- An account's end date is set in the admin; past it, its boxes, Stalker clients and recordings play nothing (D95).
- Messages from the administrator reach the boxes that run Overscan's page, with the lineup's version; Stalker clients get none yet (D96).
- Themes are files of named values that Overscan checks, for the household or a profile, from which the server rewrites the page's stylesheet (D97).
- A box records the channel it shows from now on, with or without a guide: to the end of the programme, or until it is stopped, for at most a few hours; stopping keeps what it recorded (D98).
- Each box chooses how a recording it starts on a channel ends; the household's setting is the default (D99).
- The box lists the household's recordings under way, to come and of the last day, and stops or cancels them (D100).
- A box records a channel at a time it sets, exactly from its start to its end, for at most 24 hours within a week (D101).
- Accounts beside the household's, each with its devices, profiles, end date, PIN and theme, a limit on its streams at once, and a login and a playlist token for the outputs (D102).
- Each account's M3U playlist and XMLTV guide, for players other than the boxes, behind a switch of the server and one of the account's, on the server's own networks at first (D103).
- An Xtream-compatible output for players that sign in with an account's login: channels with their guide and archive, films and series, with Overscan's own IDs (D104).
- What let a player in stops what it plays: an output turned off, a new token, a changed login, an account that ends (D105).
- Several lineups: a copy of another to start, its own edits after; each account chooses one (D106).
- A lineup's rules change many channels at once, again after every refresh; edits made by hand win over them (D107).
- Rules give a channel another channel's guide, found by name, and move its guide's times (D108).
- A channel's backups, of any source, play in turn when its own stream cannot start (D109).
- Output profiles: live channels as their sources send them, or made H.264 at up to 720p or 1080p by the server, per account or device (D110).
- M6's hardening: messages reach every account's boxes, and the capture log and the support bundle keep less of what players send (D111).
- Lineups export to one versioned YAML file, of what was changed by hand and the rules, and import as new lineups (D112).
- A rule merges the copies of a channel that sources list more than once into one channel, whose backups they become (D113).
- Each account uses every source, or only those ticked on its card, and its devices and players get only what comes from them (D114).
- 1.0 adds no feature: it brings the security review of the whole, docs that say what the code does, upgrades that keep what a household set up, packaging and the name's check (D115).
- 1.0 ships archives for amd64 and arm64, a Debian package of each and their checksums; a published image, a package repository, signed releases and `/metrics` wait until after it (D116).
- Before it changes the schema, Overscan copies the database into its `backups` folder, and keeps the newest three such copies (D117).
- CI upgrades a household from every full release since v0.3.0 with every change, and every new migration has its own upgrade test (D118).
- The name stays: the maintainer's search found no conflicting trademark (D127).
- Overscan is made for the home network: reached from away through a VPN, not from the internet; its security review is the project's own (D128).
- Upgrade one release at a time: the path from an older version goes through each full release in turn, and CI follows it too (D129).
- Each account has a page of its own, opened from the list on *Accounts*, in place of a card that opened below it (D130).
- Full releases publish a container image, built from their own archives, for amd64 and arm64 (D131).
- After 1.0: M8 playlists, M9 guides and pictures, M10 transcoding and M11 HLS output, each ending in a minor release (D132).
- A household can manage its sources in Overscan alone, which still reads other managers' output (D133).
- Overscan learns which channels work only from what happens as people watch; it never opens a channel to test it (D134).
- A source brings every category of its live channels, films and series, or only those ticked, read with the same requests either way (D135).
- A lineup can start empty and hold only what its groups take, from categories of any source; lineups made before keep taking every category (D136).
- A group can have a first number that numbers its channels and those that join it; groups sort by name, names of groups and shelves have find and replace, and merges can put sources first (D137).
- A group of a lineup, or a lineup for its groups, takes texts out of its channels' names, can put their source's short name in front, and makes the channels with the same name one, which plays its sources in the group's order (D186).
- Channels that fail to start as people watch are listed and can be hidden until they play again; each stream's details are read as it passes, shown in the admin and used by merges to prefer the best picture; the *Overview* can stop a stream (D138).
- Guides of the household's own, at an address or in a file, fill the channels that their sources give no programme, matched by guide ID and then by name, a country tag choosing between names that tie; a tie left matches nothing (D139).
- A channel's guide can be chosen by hand: a guide's channel, another channel's guide, or none, for the channel at its source, in every lineup, over matches and rules; close names are suggested, never applied (D140).
- A channel's logo is one set by hand or by a rule, else its own if it loads, else its guide's if it loads, else its name; guides can give theirs first, and Overscan checks in the background which logos load (D141). Logo packs, ZIP files of logos that the administrator uploads, fill what is left, or come first, as one setting for the server says (D184), and a channel's logo can be chosen from them by hand (D185).
- Placeholder programmes, off at first, fill the blocks in which a channel has no programme, in the guides that boxes and players read; recordings, catch-up and search never see them (D142).
- TMDB's pictures, off at first, replace a provider's film's or series' poster that is missing, does not load or is shared by many titles (D143).
- A source's channels can move to other sources, matched by guide ID and then by name, once the administrator confirms; lineups keep their numbers, names, groups and favourites (D144).
- The *Guides* page lists each source's own guide first, with what it fills and *Read now* (D145).
- M10 transcodes live TV as a whole, a group or a channel, and films and series as a whole, a shelf or a title, *as needed*, *always* with a profile the administrator makes, or *never*; the narrowest setting wins, *never* over every device's profile; VA-API graphics do the work where the server has them, with software as the fallback (D146).
- Profiles that the administrator makes, of a codec, a largest size, a quality, a highest bit rate, a frame rate, deinterlacing, HDR made SDR and the sound, beside the fixed ones; live TV, a group and a channel are transcoded as needed, always with one, or never; every live transcode's speed is watched (D147).
- The server tests at start what its graphics do through VA-API, with pictures that ffmpeg makes, and transcodes on them what passed, up to a number at a time of their own; a stream that finds them busy or failing goes to software, then as its source sends it (D148).
- The service reaches the graphics only where the administrator chooses it, through a drop-in that opens the DRM devices and the `render` group alone; the package suggests the VA-API drivers, and the image holds the free ones (D149).
- Films and series as a whole, a shelf and a title are transcoded for the boxes as needed, always with a profile, or never, the narrowest winning; *always* and D73's own transcodes go on the graphics where they make the codec, else in software; *never* keeps Overscan's own transcodes from the video (D150).
- A title set always reaches players and Stalker clients transcoded at a constant rate, which they seek in by bytes (D151).
- v1.3.0 was not published, and the pre-releases of 1.4 hold M10 with M11 (D152).
- M11 gives players that ask HLS of live channels, as sent and as transcodes, cut by Overscan at keyframes from a channel's one stream into its buffer on disk; a channel's HLS players share one connection; an account's *HLS for players* starts off; films stay on D151's MPEG-TS (D153).
- An account's *HLS for players* gives its players a playlist of one rendition for a channel's `.m3u8`, and `.m3u8` addresses in playlists asked for with `output=m3u8`; a player's HLS is a screen on the channel's shared tuner, active while it asks (D154).
- A channel that the hub transcodes for its HLS players is cut from one transcode for each channel and profile, which they share and which ends with the last of them (D155).
- M12 makes channels of the household's own from its libraries, which play films and series around the clock, with a guide, through every output; Overscan still reads what other makers of such channels publish (D157).
- A channel of the household's own plays on a clock, only while someone watches, as one transcode in one form that all its screens share; providers' films cannot be picked for it (D158).
- v1.4.0 was not published either; M10 and M11 are released with M12 in v1.5.0, whose pre-releases hold all three (D160).
- The admin has seven tabs, and a playlist, its categories, people and their devices in place of lineups, groups, accounts and lists of devices, in its pages alone (D187 to D192).
- v1.5.0 was not published either; v2.0.0 holds M10, M11, what is built of M12, and the admin's second look (D202).
- The reference client reads Overscan through the Xtream output, without a source type of Overscan's own (open question 2).
- HDHomeRun emulation waits in the backlog (open question 6).

**Open**

1. Answered: shared-tuner mode is in, off by default, the subscriber's call (D93).
2. Answered: the Xtream output (M6) is enough; the reference client needs no source type of Overscan's own.
3. GitHub organization: move the repository to one? This no longer blocks code, since the module path does not depend on it.
4. Answered: lineups and packages are one concept (D45).
5. Answered: v0.1 was a private release (D49), and the repository is public since (D80).
6. Answered: HDHomeRun emulation waits in the backlog (section 22); M6 ships without it.
7. Answered: the MAG UI keeps its device secret in a cookie, with a copy in a `SaveUserData` file (D38).
8. Publishing under the project's name: a package repository and signed releases. Until they are decided, a release holds its archives, its Debian packages and their checksums, and a full release its container image too (D116, D131).
9. A private way to reach the maintainer about conduct. Until there is one, the code of conduct names GitHub's private vulnerability reporting (D123).

---

## 21. Later stage: the household IPTV hub (M6)

Once boxes and Stalker clients are served well, Overscan can become the one IPTV server a household runs: every player in the house gets the same curated lineup through the protocol it speaks, and each person has their own login. The stage comes after households (M5) because it builds on accounts, profiles and the stream hub. It changes none of the earlier milestones, because the data model already has accounts, lineups and lineup entries with several streams.

### 21.1 Outputs

| Output | Endpoints | Notes |
|---|---|---|
| M3U playlist | `/get.php?username=…&password=…&type=m3u_plus` for players that expect the Xtream form; `/playlist/<token>.m3u` otherwise | Per account. `tvg-*` and catch-up attributes. Every link points at the stream hub, never upstream. |
| XMLTV guide | `/xmltv.php?username=…&password=…`; `/epg/<token>.xml.gz` | Only channels the account can see; times already corrected. |
| Xtream-compatible API | `player_api.php` (account info; live, movie and series categories and lists; movie and series info; short EPG and day tables) and stream paths for live, movie, series and timeshift | Overscan's stable ids are the numeric ids players see. Live as TS or HLS per account. |
| HDHomeRun emulation (stretch) | `discover.json`, `lineup.json`, `lineup_status.json`, `device.xml` | For Plex, Jellyfin and Emby Live TV. Entering the address by hand comes first; network discovery is optional. |
| Stalker API and MAG UI | Already there | The same accounts, lineups and limits. |

### 21.2 Accounts and access

- An account has a username and a password (stored as a hash), a playlist token that can be rotated, a lineup, a connection limit, an expiry and the outputs it may use.
- MAG boxes and Stalker clients belong to accounts through their devices, so one person can watch on the living-room box and on a phone under the same limits.
- An account uses every source, or only some, as a user of Jellyfin sees only some libraries: its channels, films and series are then those of its sources (D114).
- Limits are checked twice: the account's own limit and each source's limit. When a source is full, a merged channel fails over to another source; otherwise the player gets a clear error.
- M3U and Xtream clients send credentials in URLs by design, so outputs stay LAN-only by default (section 11).
- The admin's Activity page shows who is watching what, on which device, from which source.

### 21.3 Customization

- **Rules, not hand edits.** Lineup changes are ordered rules: match by source, group, name pattern, `tvg-id` or quality tag, then include, exclude, rename, regroup, renumber, set a logo, map guide data or shift guide times. Rules run after every refresh, so edits survive upstream changes; a one-off manual edit is stored as a rule too.
- **Merged channels with failover.** One lineup channel can carry several streams from different sources, in priority order.
- **Several lineups.** For example a kids' lineup or one per room; each account picks one.
- **Logos and artwork.** Upload a logo or point at one; everything is served through the artwork proxy.
- **Guide control.** Pick the guide source per channel, fix time offsets, and fill gaps with placeholder blocks so players do not show empty rows.
- **Output profiles.** Passthrough TS, HLS, or a transcode preset (for example 720p H.264 for a weak device), per account or device.
- **Movies and series.** Hide or rename categories, merge duplicates across sources, override metadata.
- **Import and export.** Lineups, rules and profiles as one versioned YAML file, for backups, sharing, or keeping a setup in git.

### 21.4 Protocol notes and conformance

- `docs/protocol/xtream-api-notes.md` (Apache-2.0), written from community documentation and tests against players, with the same documented, observed and assumed marks as the Stalker notes.
- `conformance/xtream/`: a black-box suite with fictional fixtures.
- Compatibility matrix entries per player and version, added only after testing.

### 21.5 What stays out

- Reseller panels: credits, sub-resellers, selling or renting access, branding for resale, multi-server load balancing. Overscan is for a household or a small group of friends on one server.
- Anything that hides streams from a provider or exceeds its connection limit.

### 21.6 Where it sits among other tools

Dispatcharr and m3u-editor already import M3U and Xtream and publish M3U, XMLTV, an Xtream-compatible API and HDHomeRun emulation, with per-user access (section 23). Overscan's own ground is the MAG UI, the Stalker API and the library sources; the hub stage makes that ground reachable from every other player in the house. After 1.0 the hub also covers what a household would otherwise run such a manager for (D133): choosing what each source brings, lineups of the household's own groups, guides of their own, and logos and pictures where sources leave gaps (M8, M9). It grows only where a household needs it, within the budgets of section 15, and leaves the rest to tools made for it. A household that prefers Dispatcharr or m3u-editor for stream management can keep it and feed Overscan through its Xtream output (principle 8). From M12 Overscan also makes channels from the household's libraries, as ErsatzTV and Tunarr do (D157); a household that prefers one of them can keep it, and add its playlist and its guide as a source.

---

## 22. Backlog (after 1.0)

**First: the rest of M12** (section 14, D157): filler between the programmes of the household's own channels, a channel's mark on its picture, and starting a programme over. M8 to M11, which came first after 1.0 (D132), and M13, the admin's second look, are built.

Then, in no set order: radio and audio clubs · weather and widgets · app launcher · DVB tuner sources · HDHomeRun emulation · multi-room resume · recordings sharing · `/metrics` and Prometheus dashboards · a script for the Proxmox host that makes the container · plugin system · translations · a native integration with the reference client · Ministra-style management REST (moved from M5) · Schedules Direct as a guide source, with the user's own subscription · NVIDIA graphics for transcoding · moving a stream that plays to a backup without the player asking again · HLS for films and episodes, which players seek in by time at a variable rate, beside D151's MPEG-TS at a constant rate · pausing and going back in a live channel over HLS, with a playlist over the pause buffer (D92) · an adaptive ladder of HLS renditions of one channel · HLS of channels whose sources send HLS through the shared tuner, so that their players share one connection too (D153) · for channels of the household's own (D157): breaks within a programme, at its chapter marks; picks by genre or year, and media servers' collections; music and music videos; subtitles drawn into the picture; and files sent as they are where a channel's files are alike.

---

## 23. Prior art

From their descriptions: **Stalkerhek** proxies a Stalker portal so many boxes can use one account. **Tvheadend** is a TV server for tuners and IPTV. **ErsatzTV** and **Tunarr** build live TV channels from media libraries. **Dispatcharr** (AGPL-3.0) merges M3U and Xtream sources into one lineup with guide matching, and publishes M3U, XMLTV, an Xtream-compatible API and an emulated HDHomeRun tuner, with per-user access and transcoding profiles. **m3u-editor** edits playlists and guides and offers Xtream API output and HDHomeRun emulation; **Threadfin** proxies M3U and XMLTV for Plex, Jellyfin and Emby. **ProxyStream** is a small project that merges Xtream, M3U and Stalker providers and emulates the Stalker API alongside Xtream and M3U output. **iptvnator** is an IPTV player.

None of them serves MAG boxes a native portal UI with a guide, libraries and household features, which is the gap Overscan fills. The hub stage (section 21) overlaps Dispatcharr and m3u-editor (D133), and M12's channels overlap ErsatzTV and Tunarr (D157). Overscan still reads what they publish: ErsatzTV and Tunarr can feed it through M3U and XMLTV, and Dispatcharr and m3u-editor through their Xtream output.

---

## Appendix A: MAG322w1 facts

From Infomir's datasheet and product pages: BCM75839 chipset, MIPS 4KE dual core at 750 MHz, 512 MB RAM and flash, Linux 3.3, OpenGL ES 2.0, HEVC support, 100 Mbps Ethernet, Wi-Fi b/g/n (150 Mbps, w1 variant), two USB 2.0 ports, HDMI 1.4, compatible with the MAG JS API. The latest firmware news found (2.20.09, June 2019) added Opus audio support and mentions multi-portal mode, but firmware kept coming: 2.20.14 and 2.20.16 have JS API version 349, and the box reports its model as `MAG322`. Prefer Ethernet for streaming.

## Appendix B: Glossary

- **Portal / middleware:** the server a set-top box talks to for channels, guide and VOD.
- **MAG:** Infomir's set-top box line.
- **Reference client:** a Stalker client written by the maintainer, and the first client that Overscan works with. Its code is one of the inputs to the protocol notes.
- **Handshake:** the first call that gives a box a token.
- **`cmd`:** the portal's command for an item, which `create_link` turns into a playable address.
- **Catch-up / archive:** watching past programmes.
- **Remux:** changing the container without re-encoding.
- **Device API:** the JSON API our MAG UI uses, separate from the Stalker API.
- **Account:** who may watch what: a lineup, limits, expiry and, from M6, a login. Devices and profiles belong to an account; a household starts with one.
- **Lineup:** the editorial view of live TV: numbers, names, groups, logos, guide mapping. It also says what an account may see; there are no separate packages (D45).
- **Xtream:** a widely used IPTV API (`player_api.php`) that many players speak. Overscan reads it from M2 and serves it from M6.
- **HDHomeRun emulation:** answering like a network TV tuner, so Plex, Jellyfin and Emby Live TV can use Overscan.
- **Hub stage:** M6, when Overscan also publishes M3U/XMLTV, Xtream and HDHomeRun outputs for every player in the house.
- **Overscan:** the part of a picture beyond the visible edge of a TV, and the name of this project.
