# Channels of your own

Overscan can make channels of your own from your films and series: each plays what you pick for it, in order, shuffled or with its shows mixed, with blocks of its own at times of day, around the clock, on every box and player, as a channel from a source does. This page says how to make one, how it plays, and what it takes of the server. The decisions behind it are D157, D158 and D161 to D163 in [decisions.md](decisions.md).

This is M12 as far as it goes in v2.0.0: channels, their guide, orders and blocks by time of day. Filler between programmes, a mark on the picture, and starting a programme over come after it ([plan.md](plan.md), section 14).

## What it needs

- **ffmpeg and ffprobe** on the server. A channel of your own is always transcoded, so the server needs a transcode free: *Settings* → *Converting* → *Conversions at once, on the processor* at one or more, or the server's graphics ([transcoding.md](transcoding.md)).
- **Films and series of a Jellyfin or Plex server, or of a folder** ([library-folders.md](library-folders.md)). The films and series of Xtream servers and Stalker portals cannot be picked: each would hold one of the provider's connections for as long as the channel is watched.

## Make one

*Channels* → *Made here* → *Make a channel*, with:

- a **name**;
- the **number** it would like in each lineup; where another channel has it, it goes after the highest;
- a **profile**, which makes its stream ([transcoding.md](transcoding.md), *Profiles*): its codec, its quality, and its largest size, which is the channel's picture, 1080 lines where the profile keeps the source's size. With a 4K profile the whole channel is 4K, smaller films made larger to fit, and takes the work of 4K for as long as it is watched. Its sound is AAC in stereo, or Dolby Digital where the profile says so;
- the **pictures a second**: 23.976, which suits most films and series, or 25 or 29.97, which suit programmes made for television. Every programme is made at that rate;
- a **logo**, if you like: an address, or one of your logo packs with *Choose from a pack*, shown with the channel in the lineups and on its card. The card draws PNG, JPEG and GIF logos. A WebP logo (a small one) can show in the lineups, but not on the card, which then has its plain ground.

Its page opens once it is made. Search there, under *Pick from the library*, for a film or a series, and add it; open a series' *Seasons and episodes* to add one season or one episode; or add a whole shelf. The channel plays what is listed, in order, and a series' or a season's episodes in their order, then from the top again. Move things up and down, or take them away; a change lays the schedule out again from the end of what plays now.

## Orders and blocks

**The order.** Under *How it plays*, choose how the list plays:

- **In the order listed**, and then from the top again.
- **Shuffled**: every film and episode once before any comes again, in an order of its own each round, which a restart keeps. A round never starts with what the one before ended with.
- **Shows mixed**: every film and episode once a round, with each series' episodes in their order and the shows spread through the round, so that they take turns. A film counts as a show of its own.

**Blocks.** A block plays a list of its own at a time of day, such as cartoons on weekday mornings or films on Saturday nights. Outside its blocks, the channel plays its main list. Add one under *Times of day*, with:

- a **name**;
- its **days**, and the time it **starts** and **ends**. An end before the start is the next day's: a block from 23:00 to 01:00 on Saturdays runs into Sunday. Two blocks of a channel cannot play at the same time, and a channel has at most 20;
- its **order**, as above;
- **start on time**, or not. Without it, the block starts once the programme that plays at its time has ended. With it, the block starts at its time: the programme before it is one that ends by then, and the channel shows its card until the block starts. Filler, in a later pre-release, will fill that time instead.

Its page then picks what it plays, as the channel's page does, and changes its settings. A block's last programme is the one on at its end, which plays to its end. Each list, the main list and each block's, goes on from where it stopped the last time: Tuesday morning's cartoons follow on from Monday's.

**Times are the server's.** Set the server's time zone to the household's, such as with `timedatectl set-timezone`; in a container, set `TZ`, which [compose.yaml](../deploy/docker/compose.yaml) offers. Blocks keep their times through changes of the clocks.

Any change to the order or the blocks lays the schedule out again from the end of what plays now. A new channel's first programme starts at once, even across a block's time.

The channel joins every lineup in a group of its own, as a channel of a new source does. Arrange it in *Channels* as any channel. Its source, *overscan*, belongs to Overscan, and *Sources* does not list it.

## How it plays

- **On a clock.** A channel's schedule runs from the moment it was made, whether anyone watches or not: each programme follows the one before. Overscan lays it out a week ahead and keeps it, so a restart or an upgrade moves nothing, and the channel's page shows what is on now and next. A screen that tunes in gets the programme that is on, at the place it has reached. A channel of short clips holds at most 2,000 programmes ahead, so its schedule reaches less far; those it catches up on after the server was off do not count. A server whose clock is set back past when the schedule was laid out, as one that ran ahead and was put right, lays out again what follows the programme on, each list going on from where it was.
- **Lengths.** Jellyfin and Plex say how long each file lasts, and Overscan does not measure them in the background, since each measure would take one of the server's streams. It measures a folder's files with ffprobe, a few at a time, starting with those that play soonest; the channel's page says how many are still to measure. A film or an episode whose length is not known yet, or whose server gives none, is passed over.
- **Changes.** Once what a channel can play changes, the schedule is laid out again from the end of what plays now, and what was on before stays as it was. That happens when you change what it plays, when a file is measured, when a series gets a new episode, when a film leaves its library, or when a source is turned off or on again on *Sources*. It happens too when the change came while the server was off.
- **A source that is turned off.** What it lists stays picked, but the channel passes over it, and the channel's page does not offer it to add, until the source is turned on again.
- **After the server was off.** The schedule keeps to the clock as if it had run: a channel without blocks plays on from where its list would have reached. A channel with blocks reckons where each list would have reached for up to a fortnight; after longer, each list goes on from where it stopped.
- **Only while someone watches.** Nothing runs for a channel that nobody watches. The first screen starts it, and it ends after the last one leaves, half a minute after its player stops, as any channel's stream does.
- **One stream, in one form.** ffmpeg makes the programme that is on from its file, and Overscan joins one programme to the next into one stream whose clock runs on, so that a box or a player plays straight through. Every programme has the channel's size, pictures a second and sound: a picture of another shape is set in black bars, an interlaced one is deinterlaced, HDR is made SDR, and a file without sound plays silence. Subtitles are not shown.
- **The card.** Where a file cannot be read, its source has no stream free, or nothing is laid out, the channel shows its card for that time: its logo on a plain dark ground, without sound. It shows it too for the rest of a programme that ends before its time, before a block that starts on time, and while a list has nothing that can play.

## Its guide

A channel's schedule is its guide, in every output that shows one: the box's guide, Stalker clients, an account's XMLTV guide and its Xtream login. It shows a week ahead and a day back. A time when the card shows, as before a block that starts on time, has no programme in it.

- **A film** shows by its name.
- **An episode** shows by its series' name, with its season, number and name under it, such as *S1 E2 · Fog*.
- **Each programme** has the plot of the episode, or else of the film or series, and its genre, where its source gives them. Overscan reads the details of the films that a channel plays for this, a few at a time, as a box does when it opens one.
- **A guide of your own** ([guide.md](guide.md), *Add a guide of your own*) never fills a channel of your own, even one with the same name. A guide that you choose for it by hand ([guide.md](guide.md), *Choose a channel's guide by hand*) still wins.

## Who sees it

- **Boxes, Stalker clients and players** get it as any channel: through the box's *Live TV*, the Stalker portal, an account's playlist, its Xtream login, and its *HLS* ([outputs.md](outputs.md)).
- **An account that uses every source** sees it. One that uses only some sees it when it uses *overscan*, which its page offers once there is a channel of your own, and plays it only when it also uses the sources of what the channel plays. What its screens play stops once that is no longer so: when the account stops using one of those sources, or the channel comes to play from a source that the account does not use. A channel that you remove stops on every screen.
- **A channel that plays a locked film, series or shelf** is locked, as a locked channel is, and asks for the PIN. A film or series that has left its library locks nothing.
- **A hidden film or series** can still be picked and played: you chose it for the channel.
- **A device's or an account's profile** does not apply: every screen gets the channel as its profile makes it.

## What it takes of the server

- **One transcode for each channel watched,** however many screens watch it: in software it counts against *Conversions at once, on the processor*, which films and series share, and on the graphics against their number at a time. It takes the graphics where they make the profile's codec and have room, and otherwise the processor; where the graphics fail, it goes on in software. When neither has room, it does not start: its stream answers *503 Service Unavailable*, so the box or the player shows that it cannot play it, and the log says why.
- **One stream of the source of what plays,** as a film does, for as long as each programme plays, within the source's limit of streams at once.
- **A buffer on disk,** in the data directory's `timeshift` folder, as a shared tuner's ([guide.md](guide.md), *Record and pause*), which every screen of the channel reads, and HLS for players is cut from. It goes with the channel's last screen.
- **Its cards,** small pictures in the data directory's `cards` folder.

## When it goes wrong

The log says what happened, in lines such as:

- `a channel of the household's own cannot start: the server transcodes as many streams as it may`: every transcode at a time is in use. Raise *Settings* → *Converting* → *Conversions at once, on the processor*, or let the graphics take it;
- `a channel of the household's own cannot start: this server cannot transcode with its profile now`: there is no transcode at all, or no ffmpeg that makes the profile's codec;
- `cannot measure a file that a channel plays; it is tried again later`: ffprobe could not read the file, which is passed over and tried again an hour later;
- `cannot write the guide of the household's own channels`: the guide stays as it was, and is written again at the next round, five minutes later;
- `... ; its card plays for its time`: a programme could not play, and why.

[troubleshooting.md](troubleshooting.md) has more on ffmpeg and the graphics.
