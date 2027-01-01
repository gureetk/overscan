# Running Overscan: a guide by task

What a household does with Overscan, task by task: where in the admin each is done, and which page says more. [trying-it.md](trying-it.md) walks through all of it in order, and [troubleshooting.md](troubleshooting.md) starts from what goes wrong.

The admin is at `http://<server>:8080/admin/`. Its tabs are *Home*; *Channels*, with a playlist and its categories at the side; *Library*, with *Films* and *Series*; *Recordings*; *People*, with everyone at the side and a page for each; *Sources*, with your sources, your own guides and your logo packs at the side and a page for each; and *Settings*, whose pages are listed at its side. *Add* at the top adds a device, a person, a source, a guide or a channel of your own from anywhere. *Search*, or the / key, finds a channel, a programme, a film, a person, a device, a source or a setting from anywhere (D195). On a phone the tabs are along the bottom, the last three under *More*. Times are by the server's clock.

On a new server, *Home* leads you from your first source to your first TV in four steps, which you can leave at any time (D200). From then on, *Home* starts with what needs you, each with what puts it right: a box that wants to join, with the code on its screen; a source that cannot be read, or whose subscription ends within two weeks; channels that do not start; a recording that failed; channels without a guide while a guide of yours has a likely match. Below it is what is on now, each TV with its channel's programmes along the hours, films with how much is left, and the recordings under way and soon to come, with *Stop* or *Call off* beside each; click where it comes from, such as *From main*, for what its stream holds and what is done to it. *Where it comes from* says when each source was read, what it brings and how many of its streams are in use (D189).

What a change to many channels, categories, rules, films or series did shows at the bottom of the page, with *Undo*, which puts everything back that nobody changed again since. The last 20 changes can be undone, for an hour (D197).

Commands run as the user that runs the server: on a service install, `sudo runuser -u overscan -- overscan …`, which reads `/etc/overscan/overscan.yaml`; with Docker, `docker compose exec overscan overscan …`. `overscan help` lists the commands.

## Install it

- **In a Proxmox container or on another Debian system:** unpack the release's archive and run `sudo ./install.sh`, which installs the binary, the configuration file and a systemd service ([install-lxc.md](install-lxc.md)). Or install the release's Debian package, `sudo apt install ./overscan_<version>_amd64.deb`, which does the same.
- **With Docker:** unpack the archive and run `docker compose up -d --build` in it ([install-docker.md](install-docker.md)).
- **Set the administrator's password:** `overscan admin password`, which asks for it twice. The same command resets a forgotten one.
- **The configuration file**, `/etc/overscan/overscan.yaml`, holds the server's own settings: addresses, folders, logging, ffmpeg, reverse proxies. `deploy/overscan.example.yaml` in the archive explains each. Everything else is set in the admin.

## Add a source

*Sources* → *Add a source*. *Test* reads it without saving anything; once added, Overscan reads it at once and then on its schedule. The source's page says when, and what it brings: its channels, films and series, how many of its channels its guide and its logos cover, and what the last read that changed something added or took away (D191). Below that, *How it is read* has a line for each setting, saved as you choose it; *Change*, beside its address, opens what it is and its login. ⋯ at the top renames it, turns it off or deletes it.

- **A playlist:** its address, a playlist file to upload, or the path of one on the server ([trying-it.md](trying-it.md), section 2). Overscan plays channels at `http` and `https` addresses, and leaves out others, such as `udp`, `rtsp` or `rtmp`.
- **An Xtream server:** its address, the username and the password.
- **A provider's Stalker portal:** the portal's address and the MAC address of the box that the provider registered, with its other details if the provider checks them.
- **Jellyfin or Plex:** the server's address with an API key or a token; their films and series appear on the boxes.
- **A folder of films and series** on the server ([library-folders.md](library-folders.md)).
- **Streams at once:** how many your account with the provider allows. Overscan never goes over it.
- **Public addresses only,** under *More about this source* → *May reach*: for a provider on the internet, so that nothing it lists can make Overscan reach your home network (D121). Overscan then connects to the provider directly, not through a proxy that the server's environment names.
- **What it brings:** every category, or only those you tick, for its live channels, films and series apart: *Choose*, beside each on the source's page. What it leaves out is not stored and has no guide. Overscan keeps up to 200,000 channels of one source, and as many films and series; of a source that lists more, it takes the first, and its page says how many did not fit. Leaving out categories makes room, and a smaller list loads faster on TVs and in apps: a box asks for the whole of it (D205). A new source can start with *Only those I tick, once they are read*, so that nothing reaches the lineup before you choose (D135). What becomes of a category of channels that it adds later is the line *A new category*: taken and shown, taken but hidden, or left out.

## Move to a new provider

Add the new source and let it be read. Then *Sources* → the old source → ⋯ → *Move its channels to another source*: tick the new source, or several in the order that should win where two have a channel, and *Find matches*. Overscan matches each channel by its guide ID, then by its name, as it matches guides, and lists the matches, ticked, with the channels it found none for. Untick any that is wrong and *Move the ticked channels*: in every lineup they play from the new source, with their numbers, names, groups, logos, locks, favourites, recordings and backups, and the new source's own copies of them go. The old source stays, with the channels that did not move, until you delete it (D144).

## See where programmes come from

*Sources* → *Every channel*, under *Guides* at the side, lists first the guide of each of your sources: its Xtream server's or Stalker portal's, or the one that its playlist names; then your own guides, each with how many channels it gives programmes and when it was last read; and last how many channels have none. A channel's own source's guide always comes first (D145). A source's page has *Read its guide now* under ⋯.

## Add a guide of your own

*Sources* → *Add a source* → *A guide*: the address of an XMLTV guide, gzip or not, a guide's file to upload, up to 256 MB, or the path of one on the server (D159). Overscan reads it at once and then every 12 hours. It fills only the channels whose own sources give them no programme: by the guide ID that a channel's source gives it, then by its name. Where the guide has the name in two countries, a country tag in the channel's name or its group, such as *UK:* or *[UK]*, chooses; where nothing does, the channel stays without a guide rather than take the wrong one. The guide's page says how many channels it fills, and *Every channel* at the side how many still have no guide (D139).

- **Several guides:** where two could fill a channel, the first does; *Move it up* and *Move it down* on a guide's page put them in order.
- **Public addresses only,** as for a source, for a guide on the internet.
- **Turn it off,** under the guide's ⋯, takes its programmes from its channels at once; *Turn it on* gives them back.

## Choose a channel's guide by hand

*Sources* → *Every channel*, under *Guides* → *Find theirs* lists the channels that have no guide, those that a guide of yours matched by name alone, and those whose guide you chose, each with what is on now. For a channel without a guide it suggests up to two close names, from your guides and from the channels whose own sources' guides fill them; *Use* takes one. *Choose…*, or *Guide* in a channel's panel in *Channels*, opens the channel's own page: where its programmes come from now, more suggestions, and a search of every guide's channels by name or guide ID. You can choose a guide's channel, another channel's guide, or no guide at all; *Find it as before* takes the choice back. *Channels* → *No guide*, at the side under *To sort out*, lists the channels of a playlist without one, each with its closest match and what that would show; untick those that are wrong and use the others at once (D188).

A choice belongs to the channel at its source, so it holds in every lineup and stays through the source's reads. It wins over the source's own guide, the guides' matches and a rule's *use another channel's guide*; a rule that moves the guide's times still moves them. A guide's channel that filled nothing before has no programmes until Overscan reads its guide again, which it does at once. Suggestions are never used on their own: check what is on before you take one (D140).

## Logos

A channel's logo is, in this order: one you set by hand, in its panel in *Channels* → *Logo*, an address, a logo of a pack (*Choose from a pack*) or *None*; a rule's; else its source's, if it loads; else its guide's, if it loads; else a logo pack's, if one has it; else none, and devices show its name. *Sources* → *Every channel*, under *Logos* → *Which logo wins* can put guides' logos or packs' logos before the source's; that a guide's come first can also be set for one guide alone, as below. Its guide's is the icon that a guide of yours gives the channel that fills it, or that its source's guide gives it. *Its logos*, on a guide's page, says when a guide's icons are used: where a channel's own is missing or does not load, before it, or never. A source's page has the same for its own guide, *More about this source* → *Its guide's logos*, not used until you choose. Overscan checks in the background, a logo at a time, whether the logos that channels choose between load, as soon as a guide has been read and every five minutes, so a box is never given one that does not; the panel says where each channel's logo comes from (D141).

### Logo packs

A logo pack is a ZIP file of logos that you upload on *Sources* → *Add a source* → *Logos* (D184). Overscan finds each channel's logo in it by the picture's name:

1. The channel's guide ID: `ExampleOne.uk.png`.
2. The channel's name and its country: `example-one-uk.png`, `uk-example-one.png`, or `example-one.png` in a folder named `uk` or `united-kingdom`. Capitals, spaces, hyphens and marks of quality such as *HD* make no difference; numbers and *+1* do.
3. The channel's name alone, for a channel that shows no country in its name, its group or its guide ID, from the countries that you tick for the pack. *Countries*, on the pack's page, lists them, and says how many more channels each would give a logo.

A channel that fits none of these keeps the logo it had, rather than take a wrong one. Overscan looks again each time that a source or a guide has been read.

- **What it takes.** ZIP files of up to 256 MB, with PNG, JPEG, GIF and WebP pictures of up to 4 MB each (WebP up to 512 KB), and at most 50,000 of them. SVG pictures are left out, since boxes cannot show them; the pack's page counts what was left out. For a RAR, 7z or tar file, unpack it and make a ZIP of the pictures. A ZIP that a code-sharing site makes of a whole project works as it is.
- **Which come first.** The form asks, with the packs' own chosen for your first pack. *Which logo wins*, under *Every channel*, changes it at any time.
- **Several packs.** At most ten. Where two have a logo for a channel, the first one's shows; *Move it up* and *Move it down* on a pack's page order them, and ⋯ → *Turn it off* sets one aside without deleting it.
- **A newer file.** *Replace*, beside *File* on the pack's page, replaces the pack's file and keeps its name, its place and its ticks. A logo that you chose by hand stays if the new file has it, under the same name or as the same picture; else its channel finds its logo by itself again, and the page says for how many that is so.
- **Whose logos they are.** Channels' logos belong to their owners. Overscan ships none, and shows those that you upload to your own devices.

#### Channels without a logo

*Sources* → *Every channel*, under *Logos* → *See the channels* lists the channels that devices show by name, for want of a logo, those whose logo a pack found by name alone, and those whose logo you set by hand. Beside a channel without one stand up to three logos of your packs with close names: *Use* gives it one, in every playlist but those where you set another by hand. Overscan never uses a close name by itself. *Choose…* shows more of them, and finds any logo of your packs by its file's or its folder's name. *Channels* → *No logo* lists those of one playlist, each with its closest match, to use one by one or all those left ticked (D188). A channel's panel has the page behind *Choose from a pack*, there for its own playlist unless you tick every one, and so has a channel of your own on its page (D185).

A logo chosen this way comes before rules and every other logo, and stays through your sources' reads. *Undo* on the *By hand* list, or *Automatic* in the panel, lets the channel find its logo by itself again. Turning a pack off keeps the logos chosen from it; deleting it gives its channels their automatic logos back, and Overscan says first how many they are.

Some providers give one picture to every channel that lacks a logo. *Same logo on many* → *Use another if there is one*, on the same page as *Which logo wins*, puts a guide's or a pack's logo before such a picture, and lists its channels among those without a logo. It is off at first, since some families of channels do share one logo.

## Placeholder programmes

*Sources* → *Every channel*, under *Guides* → *Where a channel has no programme*, which shows nothing at first, fills the hours in which a channel has none: boxes and players see a programme named after the channel in each half hour, hour, two hours or three hours, from midnight, that has none, over the next two days. Placeholders cannot be recorded or played from an archive, and searches do not find them (D142).

## Arrange the channels

*Channels* shows what your TVs get: one playlist at a time, chosen at the top of the side, with its categories below it. In the admin's pages a lineup is a *playlist*, and its groups are its *categories*; the API, the log and this guide's other pages keep the older names (D188). Categories, names, numbers, hidden channels, locks and stream repair stay as you set them when sources change (D47).

Click a channel to change it in the panel at the right, or tick several (*Select* on a phone) to hide, show, move or lock them together. The search finds a channel by its name or number, hidden ones too. At the top right, *List* shows the channels, *TV guide* their programmes along the hours, *Categories* what each category brings in, and *Rules* what changes channels as they come. *To sort out*, at the side, counts the channels that do not start, that have no guide, that have no logo, and that are hidden, and lists each.

- **A category's settings:** open the category, then *Category settings*, for its name, whether TVs show it, its lock, and the first number of its channels, such as 100: a channel that joins it later takes the next free number after its last, and numbers you keep yourself stay. *Sort by name* there puts its channels in the order of their names, 2 before 10 (D137), and *Merge it into…* puts them all in another.
- **Find and replace** in the names of every category, with *Categories* → *Change names*, or of every shelf, with *Library* → *Arrange shelves* → *Change names*: to take a provider's prefix out of all of them, for example (D137).
- **Rules** change many channels at once and keep doing so: hide a category, rename, renumber, give a logo, use another channel's guide or move its times, merge the copies of a channel ([rules.md](rules.md)).
- **What plays in a channel's place** when its own stream cannot start: a channel's panel, *If it fails* (D109).
- **Transcoding:** *Settings* → *Converting* has profiles for H.264 up to 1080p and HEVC up to 4K, makes profiles of your own, of a codec, a largest size, a quality, a highest bit rate, the pictures a second, deinterlacing, HDR made SDR, 10 bits and the sound, and says whether live TV is transcoded as needed, always with a profile, or never. A category's settings and a channel's panel, under *Convert*, say the same for them; the narrowest wins, and *never* wins over every device's profile. Accounts and devices can choose the profiles you make. Transcoding in software needs *Conversions at once, on the processor* there at one or more, and *Home* shows how fast each one goes, among a stream's details (D147). The page's *Graphics card* says what the server's graphics can do through VA-API, as tested at start, and how many streams they transcode at a time; [transcoding.md](transcoding.md) says how to give Overscan its graphics (D148).
- **Channels that fail:** a channel whose stream failed to start the last time someone played it is listed under *To sort out* → *Not starting*, with what happened, where it can be hidden until it plays again, one at a time or all at once; its panel and *Home* do the same. A hidden channel shows again by itself once its stream plays, in place of another channel or as its copy. A stream plays once it shows that it is MPEG-TS: what a source sends in its place, such as an error page, does not count. Overscan learns this only as people watch, and never opens a channel to test it (D138).
- **What a stream holds:** a channel's panel shows its picture's resolution once it has played, such as 1080i or 2160p HDR10, the codecs and the frame rate, under *Picture and sound*; a merge rule can show first *The best picture seen* (D138).
- **Several playlists,** such as one for children: *New*, at the side, then *A copy* of one that you have; tick who gets it there, or choose each account's on its page (D106).
- **A playlist of your own categories** starts empty and holds only what its categories bring in: *New* → *Your own categories*, optionally with the source in front of names, and with a channel that several sources have shown once. Add a category, then *Add from your sources*, and tick what it brings in, from any source. A channel that a source adds to one of them joins at the next refresh, numbered after the last. The side says who has the playlist, and its *Settings* on what (D136).
- **Names and failover for each category:** *Categories* → a category takes texts such as `UK |` out of its channels' names, and offers those that many names start with; puts the short name of the source in front, as in *ONE | Harbour News*; and makes the channels with the same name one, which plays your first source, then the next when a stream does not start. The preview at the right shows how the channels would look before you save. The playlist's *Settings* set it for all the categories that have none of their own. A source's short name is on that page and on the source's own, under *More about this source*. A name you set on a channel yourself stays as it is, and counts when channels are compared (D186).
- **Your own playlist from several providers,** then: a playlist of your own categories, what each brings in, and its names and failover. A category of a source goes to one place in a playlist at a time.
- **Every playlist as one file,** to keep or to take to another server: a playlist's *Settings* → *Copies and files* ([lineup-file.md](lineup-file.md)).

## Add a box

On the MAG box, set the portal to `http://<server>:8080/c/` and restart the portal. It shows a six-digit code: type it on *Add* → *A device*, and say whose the box is and what you call it (or `overscan devices approve <code>`). The box then shows Home, and comes back after a restart without another approval ([trying-it.md](trying-it.md), section 3).

- **Its page.** *People* lists each person's devices, with what each plays. Click one to rename it, give it to somebody else, choose the profile that it plays as, see what it can play, or take it away.
- **Profiles** for those who share a TV, each with favourites and resume points of their own, and a PIN if you like: *Profiles*, on the page of the person whose boxes they are.
- **The parental PIN** and locks: *Settings* → *Parental lock*, and the lock on a group, a channel, a shelf or a title.
- **Messages** to one box or every box: *People* → *Message the TVs*.
- **A theme** for the boxes: *Settings* → *On the TV* ([themes.md](themes.md)).

## Add a Stalker app

In the app, add a Stalker portal at `http://<server>:8080/stalker_portal/c/` with a MAC address of its own, never a box's. Its first connection is refused, and it then waits to join on *Add* → *A device* ([trying-it.md](trying-it.md), section 4; [compatibility.md](compatibility.md) for StbEmu, OTT Navigator and TiviMate).

## Add a TV app

VLC, Kodi, TiviMate and other apps sign in with a person's login, as to an Xtream server, or read a playlist and a guide at that person's links. *Add* → *A device* → *A TV app* makes both, with a password to copy; the same is on the person's page, under *For a TV app*, with when each was last used ([outputs.md](outputs.md)). TV apps are off at first: *Let TV apps in* turns them on for everyone. They are let in from your own networks only, unless you choose otherwise in *People* → *TV apps*.

## Add a person

*Add* → *A person* opens the new person's page. Give them a device that is there already with *Whose*, in its panel, or say *Someone new* as you let a box in. Under *What they get*, their page has the playlist and the sources that they get, how many streams they play at once, how live channels are sent, a PIN, the last day that they play (*Until*), and how Overscan looks on their boxes (*TV pages*). The API and the command line call a person an account.

## Watch in the browser

*Watch here* plays something in the admin's page, to see whether it works or what it looks like (D201): in a channel's panel in *Channels*, on the programme that is on now in the *TV guide*, in the panel of a film or a series in the *Library*, and on the page of a channel made here. What is hidden from your TVs can be watched too.

- **It uses one of the source's streams while it plays,** and the page says how many the source has; a channel that a TV plays already uses no other. *Stop* gives it back, and so does closing the panel or the page. Nothing plays until you press the button.
- **Browsers:** Safari, and Chrome and Edge that are up to date. Firefox plays only films whose files it can play as they are.
- **What the browser cannot play is converted:** the sound of any channel or film, and its picture where *Settings* → *Converting* lets this server convert. The line under the picture says so. In a film that is converted, move with the slider under the picture.
- **When it does not start,** the page says why, such as what the source answered.

## Record and pause

- **Recordings:** *Recordings*, give them room. Then pick a programme in *Channels* → *TV guide*, and *Record* (D193): *Just this one*, *Every Friday*, on the day that it is on, or *The whole series*, each episode once (D194). Where several people have the playlist, choose who it is for. A programme that will be recorded has a red dot there, and *Call it off*. What is recorded every week or as a series is listed on *Recordings*, with when the next one is, and *Stop*. A box records from the guide, from *Live TV* and full screen (green or REC), or by time from its *Recordings* screen. They play on *Movies* → *Recordings*. When their room is used, recording stops and *Home* says so, unless *When that is used* on *Recordings* lets old ones go: the oldest that somebody has watched to its end, or the oldest, watched ones first. *Keep* beside a recording holds on to it, and the page lists those that went (D199).
- **Pause live TV:** *Settings* → *Playback* → *Pause live TV*, how much to keep.
- **The shared tuner:** *Settings* → *Playback* → *One stream for boxes on the same channel* lets screens and recordings on the same channel share one connection to its source, which matters for a source that allows one stream. Whether your provider allows it is between you and them.

## Films and series

The films and series of Xtream servers, Stalker portals, Jellyfin, Plex and folders appear on the boxes' *Movies* and *Series*, and in the admin's *Library*, by their posters (D192). At its side are the films and the series, by their shelves.

- **One title:** click it for its plot, its shelf and its source, where its poster comes from, who watched it and how far they got, and to hide it, lock it, say whether it is converted, or put it on a channel of your own. *Tick several* does the same to many.
- **A shelf:** open it, then *Shelf settings*, for its name, whether TVs show it, its lock, and what is converted. *Arrange shelves*, at the side, puts them in the order that TVs show them.
- **To sort out,** at the side, lists the films and series that have no poster, or one that did not load, and those that are hidden. *Added lately* lists what came in the last two weeks.
- **A new source** is read as you open its films or its series here, or on a box, for the first time.
- **What a box cannot play** goes through ffmpeg: *Settings* → *Playback* → *Change sound that a box cannot play* for its sound, and *Settings* → *Converting* for its video, on this server or on a Jellyfin server.
- **What is transcoded:** *Settings* → *Converting* → *Films and series* says whether films and series are transcoded for the boxes as needed, always with a profile, or never, and *always* for players and Stalker clients too, which can seek in such a transcode; *Convert*, in a shelf's settings, in a title's panel and in the bar of ticked titles, says the same for them. The narrowest wins, and a series' episodes follow it. On the server's graphics where they make the profile's codec ([transcoding.md](transcoding.md), D150).
- **The playback check,** in the box's own *Settings* → *Playback Check*, measures what that box plays.
- **Details from TMDB** for a folder's titles, with a key of your own: *Settings* → *Film details*.
- **One poster for each film and series**, the same on every box and in every player: its source's, from its list or, where that one is missing, does not load or is a placeholder that many titles share, from its details once a box or a player has opened it. A title with only a placeholder has none, and shows its name (D179).
- **Missing posters looked up in the background,** for an Xtream server: its page in *Sources* → *More about this source* → *Missing posters* → *Look them up in the background*, off at first. Overscan then asks the server about its films and series without a poster, one every 2 seconds at the most, beginning with what was added last, and shows the posters that the answers name. It waits while someone watches that source, and rests for an hour after a failure. Some providers may not like so many questions in a row, and a long list takes hours (D183).
- **A Stalker portal's films and series in TV apps:** pick the categories that the apps get, in *Sources* → the portal → *TV apps* → *Pick*, for films and for series apart. Overscan loads the names of the categories when you open that page. A portal gives its titles 14 at a time, and an app with an Xtream login takes whole lists, so Overscan reads what you pick in the background, 14 titles every 5 seconds: 1,000 titles take about seven minutes, and 10,000 about an hour and a quarter. Nothing is read until you pick something, and the categories that you don't pick don't show in the apps; MAG boxes browse every category all the same. The page shows how many titles a category has once its first page was read, which is soon after you pick it, and how far the reading is. It waits while someone watches that source, goes on after a restart, and afterwards asks only for what is new, once a day. Some providers may not like so many questions in a row, so pick what you watch (D204).
- **Pictures from TMDB** for the films and series of Xtream servers and Stalker portals, once that key is saved: *Settings* → *Film details* → *Fill in a provider's missing posters*, off at first. A title whose source gives it no poster that can be shown takes TMDB's, looked up in the background; its own comes back once it loads (D143).

## Channels of your own

*Own channels* makes channels of your own films and series, from Jellyfin and Plex servers and folders, which play what you pick around the clock on every screen ([channels.md](channels.md)).

- **Make one:** *Own channels* → *Make a channel*, with a name, a number, a transcoding profile and its pictures a second; then, on its page, add films, series, seasons, episodes or shelves, in the order they should play.
- **Its guide** is its schedule, a week ahead, in every output: the box's guide, Stalker clients, the XMLTV guides and the Xtream login.
- **People with only some sources** see such channels when *overscan* is ticked on their page, and play one when the sources of what it plays are ticked too.
- **Each channel watched takes one transcode,** however many screens watch it: *Settings* → *Converting* → *Conversions at once, on the processor*, or the graphics.

## Back up, upgrade, go back, remove

- **A backup:** *Settings* → *Backups* makes one now, or every night or week, lets you download it, and goes back to one. Keep a copy of the key file apart, once ([backup.md](backup.md)).
- **An upgrade** keeps everything, and copies the database first when its schema changes ([upgrading.md](upgrading.md)).
- **Going back** to the version before: [upgrading.md](upgrading.md), *Going back*.
- **Removing it:** `sudo ./install.sh --uninstall`, or `sudo apt remove overscan` for the package. Both keep the configuration and the data ([install-lxc.md](install-lxc.md)).

## Away from home, and behind a reverse proxy

Overscan is made for the home network (D128). Away from home, connect to the home network through a VPN, such as WireGuard, Tailscale or your router's own, rather than forwarding Overscan's port: boxes, players and the admin then work as they do at home, and the outputs' check of your own networks lets them in.

Overscan speaks plain HTTP. If you put a reverse proxy with TLS in front of it on the home network, name the proxy's address in `trusted_proxies` in the configuration file, so that Overscan knows who each client is (D119, [security.md](security.md)).

## When something goes wrong

- **What is playing:** *Home* → *On now, at home*, each TV and player with what its stream holds, and *Stop* to end one that a forgotten player holds (D138).
- **The log:** `journalctl -u overscan -f` on a service install, `docker compose logs -f` with Docker. Each line says what happened in plain words.
- **The support bundle,** on *Settings* → *Help*: the settings, the lineup's counts and the log's last lines, without addresses, logins or most of each MAC address, to read or to attach to a report.
- **The requests that Overscan did not understand,** on *Settings* → *Help*, the capture log: what Stalker clients and players asked for that Overscan does not answer.
- **A channel:** `overscan debug channel <number>` checks what its source sends and what a player gets ([trying-it.md](trying-it.md), section 6).
- **By symptom:** [troubleshooting.md](troubleshooting.md).
