# Troubleshooting

What to check when something goes wrong, by what you see. [guide.md](guide.md) says where each setting is.

**Start with the log.** On a service install, `journalctl -u overscan -f` shows it as it is written; with Docker, `docker compose logs -f`. Each line says what happened in plain words, with the source, channel or device it is about. Addresses of sources and streams never appear in it, only their hosts.

## The server

**It does not start after an upgrade.** Its log says why in its last lines.

- *the backup failed, so the database is as it was*: before it changes the schema, the server copies the database into `backups` beside it, and could not (D117). The disk is usually full: free some room, and start it again.
- *the database's schema version is N, newer than the M this build knows*: a newer version upgraded the database, and an older one cannot open it. Install the newer version again, or go back as [upgrading.md](upgrading.md) says, with the copy made before the upgrade.
- *config /etc/overscan/overscan.yaml, line N: …*: the configuration file has a mistake on that line, such as a setting that does not exist (the message names the nearest one), a value of the wrong kind, or indentation with tabs. *config: listen …* means an address without its port. The message never shows the file's values. [`deploy/overscan.example.yaml`](../deploy/overscan.example.yaml) explains every setting.

**It stops, and the system says that it ran out of memory.** `journalctl -k` names `overscan` in an *Out of memory* line, or Docker says that the container exited with code 137. Give its machine or container more memory, or set `memory_limit` in the configuration file to about half of what the server has once ffmpeg's transcodes have theirs (D167, [`deploy/overscan.example.yaml`](../deploy/overscan.example.yaml)), so that it collects its garbage before it nears the container's limit. Transcodes take memory of their own: a smaller number at a time, on *Settings* → *Converting* → *Conversions at once, on the processor*, leaves the server more.

**The admin's page does not open.** Check that the server runs (`systemctl status overscan`), and the address: `http://<server>:8080/admin/`, unless `admin_listen` gives the admin an address of its own, which the log's `admin listening` line names.

**The admin says to wait before signing in again.** Five wrong passwords from one address, or fifty from all addresses, within 15 minutes make sign-ins wait (D44). Wait as long as it says. A forgotten password is set again on the server with `overscan admin password`.

## Sources

**A source's page says that its last read failed.** The page, and the log's `source refresh failed` line, say why: the server answered with an error, an address cannot be reached, or the login was refused. What it listed before stays.

- *the source may reach public addresses only, and … is not one*: the source is kept to public addresses (D121), and its address, or one that it leads to, is on your own networks. Choose *Any address* under *More about this source* → *May reach* on its page if the source is meant to be at home.
- *the playlist is not a regular file*, *the playlist file does not exist*, *Overscan may not read the playlist file*: a playlist file's path names something else, nothing, or a file that the `overscan` user cannot read. The service cannot see home folders or `/tmp`; upload the file on the source's page instead (D156), and a guide's file on the guide's (D159). After a restore of the database alone, an uploaded file is missing until it is uploaded again.
- *its address was saved with another key file*: the key file is not the one that saved it. Put the right key file back, or enter the address again ([backup.md](backup.md)).

**Channels, films or series are missing from a source.** *What it brings*, on its page, says how many it takes of what it lists, and what the last read that changed something added or took away; *Choose* shows each category with how many channels or titles it held at the last read. In *Channels* → *Hidden*, a channel marked *Left out* is in a category that the source no longer brings, and one marked *Gone* is one that the source no longer lists: each stays a week, then goes. The log's `source refreshed` line counts what was left out (`left_out=`). A source that lists more than 200,000 channels, films or series brings the first 200,000: its page says how many did not fit, and the log `a source lists more channels than Overscan keeps of one`. Leave out the categories that nobody watches under *Choose*, and read it again (D205).

**The guide is empty, or its times are wrong.** A source's page says when its guide was last read and how many of its channels it covers, and the log says `guide read`, or `guide read failed`. A channel without a guide of its own can take another's with a rule, and a rule can move a guide's times for a channel that shows its programmes later than the guide says ([rules.md](rules.md)). Past programmes that start at the wrong time need the source's *Catch-up times*, under *More about this source*.

**A guide of your own fills too few channels.** It fills only channels that their own sources give no programme, by guide ID and then by name (D139). Its page in *Sources* says how many it fills, by ID and by name, and the log's `guide read guide=… fills=… by_name=…` line says the same; `channels matched with the guides again` follows a change to the sources. A channel whose name the guide has in two countries, or twice in another quality, gets no guide unless a country tag in its name or group, such as *UK:*, or its exact name chooses one. A guide's channels are only those that it lists before its first programme, as XMLTV has them. Channels that a source adds later get the guide's programmes at its next read, within an hour. *Sources* → *Every channel*, under *Guides* → *Find theirs* lists the channels left without a guide, with close names to choose from by hand (D140).

**A channel has no logo, or the wrong one.** Its panel in *Channels* says where its logo comes from. A source's logo that does not load gives way to its guide's, once Overscan's check in the background finds that it does not load: a guide of yours does so unless its *Its logos* says not, and a source's guide once *Its guide's logos*, under *More about this source*, says so. A logo that loads but is wrong can be set by hand in the panel, or chosen from a logo pack with *Choose from a pack*, or guides' or a logo pack's logos set to come first, on *Sources* → *Every channel*, under *Logos*. *Channels* → *No logo* lists the channels that show none, with what is close to their names, *See the channels* there those of every playlist, and where one placeholder picture stands for many, *Same logo on many* → *Use another if there is one* puts any other logo before it (D185). The support bundle's `guides.txt` counts the logos checked and those that do not load (D141).

**A logo pack gives a channel no logo.** Its picture's name must be the channel's guide ID, or hold the channel's whole name and its country ([guide.md](guide.md), *Logo packs*). If nothing says which country the channel is from, tick its country on the pack's page in *Sources*. If that page says that its file is no longer in the data folder, as after a restore, put the file in again. Or choose its logo by hand, from the close names that *Every channel*, under *Logos* → *See the channels* offers. The support bundle's `logos.txt` counts what each pack gives (D184, D185).

**A channel shows another channel's programmes.** On *Sources* → *Every channel*, under *Guides* → *Find theirs* → *By name*, check what is on for the channels that a guide of yours matched by name alone; *Choose…* gives one the right guide's channel, another channel's guide, or none. A choice by hand wins over the source's own guide and over rules, so a channel whose source's guide is wrong can take another (D140).

## Boxes and Stalker apps

**A box shows *Waiting for approval* with a code.** Type the code on *Add* → *A device* in the admin, or run `overscan devices approve <code>`. A new box that does not appear there may be behind a full list: at most 100 devices wait at a time, and the box then says so in place of a code. Turn away those that should not wait, or let in the box's MAC address under *It shows no digits*, and the box shows its code.

**A box shows *Waiting for approval* without a code, and says that a request to pair under its MAC address waits already.** That request is kept for five minutes. It is the box's own if the box was restarted, or lost the server's answer, before it had kept its secret; otherwise another device asked under the same MAC address. If the admin shows a code that no box of yours shows, do not let it in. The box gets a code of its own within a few minutes, or at once after `overscan devices remove <MAC>`.

**A box that was approved by its MAC address shows a code.** Approving a MAC address is for Stalker clients, and pairs nothing. Let in the code that the box shows. A box that was paired by mistake, or in place of a Stalker client, is unpaired with *Take it away* → *Ask for its code again*, in its panel on its person's page, or with `overscan devices unpair <MAC>`. The device then waits for approval again: approve the code that the right box shows, or the MAC address for a Stalker client. What the unpaired box plays stops.

**A box shows *This box is blocked*.** It was turned away: let it in again on *People* → *Turned away*.

**A box shows *This account has ended*.** The end date of the person whose it is has passed: change it or remove it on their page in *People*, at *Until*.

**A Stalker app cannot connect.** It waits to join, once it has tried to connect: let it in on *Add* → *A device*. It needs a MAC address of its own: the Stalker API refuses the MAC address of a box paired with Overscan's page.

**A channel does not play.** The box says why. A channel that is missing altogether may be hidden, in a group that is hidden, in another lineup, or from a source that the account does not use (*Sources* on its page).

- *All connections to this source are in use.*: the source plays as many streams as its *Streams at once* allows, and Overscan never goes over it. The log says `stream refused: the source is at its connection limit`. *Home* says how many of each source's streams are in use, and *On now, at home* there what holds them, and *Stop* ends a stream that a forgotten player holds. Stop a stream elsewhere, or turn on *Settings* → *Playback* → *One stream for boxes on the same channel* if screens watch the same channel.
- *This account plays as many streams at once as it may. Stop one elsewhere first.*: the limit of the person whose it is, at *Streams* on their page in *People*. The log says `stream refused: the account plays as many streams as it may`.
- A film that was paused, or a past programme, does not go on: while it was stopped it held no connection, and another stream has taken its place since. The log says `a stream that had stopped cannot go on`, with the limit that is full. It goes on from where it was once a stream elsewhere stops. A player that pauses by no longer reading, for more than a minute, loses its connection to the server, since the server ends a request whose player has taken nothing for a minute (D172); it goes on by asking again, which needs a place.
- Nothing plays, or the picture stays black: the log says `a stream's source refused it` with what the source answered, or `cannot reach a stream`. A channel can have backups that play when its own stream cannot start. `overscan debug channel <number>` checks the channel from the server ([trying-it.md](trying-it.md), section 6).

**A channel has disappeared from the boxes, and *Channels* → *Not starting* says *Hidden until it plays again*.** Its stream failed to start, and it was hidden until it plays again, there, on *Home* or in its panel. Show it again there, or choose another channel to play in its place under *If it fails* in its panel: it shows again by itself once its stream plays, in place of another channel or as its copy. The hub counts a stream as played once it shows MPEG-TS, which live channels' streams are; an error page that a source sends with a status of 200, or any other kind of stream, does not count, and the log says so once.

**A channel stops on one player when another opens the same link.** A channel's link plays one stream at a time (D166): a request for it while it plays ends the one before, which is what a player that connects again needs. The log says `a stream's link was asked for again while it played, so the request before it ended`. A link copied from one player to another makes the two take the stream from each other. Every box, Stalker app and player gets links of its own from Overscan, and each then counts as a stream.

**A channel stutters, skips or jumps back.** Set it to be repaired in its panel in *Channels*, under *Picture and sound* (D57): its stream then goes through ffmpeg, which the log's start lines say it found.

**A transcoded channel stutters, or *Home* says *It is converted too slowly, and stutters*.** This server's processor cannot make the stream as fast as it comes. The log says `ffmpeg transcodes a live stream more slowly than it comes`, with how fast it went. On *Settings* → *Converting*, a profile with a smaller size, at most 30 pictures a second, or H.264 rather than HEVC takes less of it, and 4K takes more than most processors have (D206); so do transcoding fewer channels at once, and the server's graphics (D148). A channel that a device plays as it is can be set never to be transcoded (D147).

**The *Graphics* card says there are no graphics to transcode on.** It says why, as the log's `no graphics for ffmpeg to transcode on` line does (D148):

- *Overscan sees no graphics: /dev/dri is not there*, or *sees no render device*: the service, its container or its sandbox has not been given the device. [transcoding.md](transcoding.md) says how, for systemd and for a Proxmox container.
- *cannot open /dev/dri/renderD128: permission denied*: the user that runs Overscan is not in the device's group, usually `render`; in a container, the group's ID must be the one in the container.
- *no VA-API driver works with these graphics*: install the driver, `intel-media-va-driver` for Intel graphics or `mesa-va-drivers` for AMD graphics, then *Test again*.
- *the graphics encode neither H.264 nor HEVC*: the driver or the graphics cannot; the steps under *What the test tried* say what ffmpeg answered.

`overscan gpu`, run as the user that runs Overscan, tests the same way and prints it.

**A transcode is in software, though the graphics make its codec.** The log says why as it starts: the graphics transcode as many streams as they may (`most=`), or ffmpeg could not transcode it on them, with its last words. The *Graphics* card's number at a time may be *Off*. A channel that the graphics failed to decode part way is decoded in software until *Test again*.

**A profile's highest bit rate does not hold on the graphics.** Some graphics keep to a bit rate only with their firmware loaded, as Intel's do in low-power mode; the card then says that they keep none, and they keep a constant quality instead. [transcoding.md](transcoding.md) names the firmware.

**HDR looks washed out, or its skies show bands, after a transcode.** Washed out: the screen has no HDR, and the picture kept it; only graphics make a live channel's SDR. Bands: the profile makes 8 bits. [transcoding.md](transcoding.md#hdr-and-10-bits) says which profile does what.

**A channel is not transcoded, though its profile says so.** The log says why when the stream starts: converting is off on *Settings* → *Converting*, the number at a time is reached, the server's ffmpeg lacks the encoder that the profile needs (`needs=libx265` for HEVC, `needs="libx265 at 10 bits"` for a profile at 10 bits), or the channel, its group or live TV says never (`it is never transcoded`, with `set_by`). A recording, and a check with `overscan debug channel`, are never transcoded.

**A film does not play, or plays without sound or picture.** The box's *Settings* → *Playback Check* learns what the box plays, and the admin's *Settings* → *Playback*, for sound, and *Settings* → *Converting*, for video, say what may go through ffmpeg. The log says whether ffmpeg and ffprobe were found as the server started. *The server is transcoding as many films as it may at once.* means that the number set there is reached.

**A film is transcoded, or is not, against what its setting says.** The log says why as it starts, with `set_by`: the title, its shelf, or films and series. `which is set never to be transcoded, so it plays as it is` means that one of them says never, though the box may not play the video. `cannot transcode with its profile now; it is transcoded as needed` means that transcoding in software is off and the graphics cannot make the profile's codec. `ffmpeg could not transcode a title on the graphics` gives ffmpeg's last words, and what takes over. Players and Stalker clients get a film transcoded only where its setting says always (D151). `a player cannot seek in a title's transcode` says why one plays from its start, without seeking: its file's length is not known, or neither the graphics nor this server's processor can keep to a bit rate for the profile's codec.

## Players

**A player gets *404 page not found* for its playlist or login.** TV apps are off, for everyone at *People* → *TV apps*, or for that person: *Can sign in* and *Links work*, on their page. *Make new links* replaces the old ones, which then answer 404.

**A player gets *403*: *Overscan's outputs answer players on its own networks only.*** The player is not on your own networks, or comes through a reverse proxy that names no client. Away from home, connect through a VPN into your home network; behind a reverse proxy, name it in `trusted_proxies` ([outputs.md](outputs.md), D119).

**After moving channels to a new source, some are still on the old one.** Only the channels that found a match, and that were ticked, move; the others stay on the old source, which keeps them until you delete it. *Move its channels to other sources* again lists those left, to match against other sources (D144). Deleting the new source takes the moved channels with it.

**A TV app shows no films or series of a Stalker portal, or few.** An app with an Xtream login gets only the categories that you picked for TV apps, and nothing is picked at first: *Sources* → the portal → *TV apps* → *Pick*. The portal gives its titles 14 at a time, and the app gets what Overscan has read; the portal's page says how far that is (D204). Then have the app read its lists again: most keep them for a day or more.

**A film or series has no poster, though its source gives one.** At least ten of the source's films, or of its series, have the same one, so it is a placeholder, and boxes show the title's name instead (D179). Opening the title reads its details from the source, which often name its own poster; it is then shown everywhere. For an Xtream server, *Missing posters* → *Look them up in the background*, on its page in *Sources*, does so for every title without one, a few seconds apart (D183). *Settings* → *Film details* → *Fill in a provider's missing posters* finds others on TMDB, with a key.

**A film or series shows another title's poster.** With *Fill in a provider's missing posters* on, Overscan takes TMDB's poster where a title's source gives none that can be shown, finding it by its TMDB ID or else by its name and year (D143). A wrong match comes from a name that TMDB has for another title of the same year: turning the switch off, on *Settings* → *Film details*, gives every title its source's pictures again.

**Programmes named after their channel fill a player's guide.** These are placeholder programmes, for the hours in which a channel has none: *Sources* → *Every channel*, under *Guides* → *Where a channel has no programme* → *Nothing* turns them off (D142). Players keep the guide they read until they read it again.

**A player's login fails though it is right.** After five wrong logins from one address within 15 minutes, even the right one waits until the first of them is 15 minutes old.

## Recordings

**A recording failed.** The admin's *Recordings*, and the box's *Recordings* screen, say why for each: the source was at its limit, the folder was full (*Recordings* → *When that is used* can let old ones go, D199), the account no longer uses the channel's source, or the source refused the stream. On a source that allows one stream, the box and a recording of another channel take turns; with one stream for boxes on the same channel, a recording of the channel that the box watches shares its connection.

**A series that is recorded missed an episode, or recorded one twice.** An episode is recorded once, told apart by its number in the guide, such as S1 E2, or by its subtitle; where the guide gives neither, each showing is recorded (D194). An episode whose recording failed is recorded at its next showing. *Recordings* → *Every week and whole series* says when the next one is: *Not in the guide yet* means that the guide shows none of that name on that channel in the next fourteen days. A series that the guide gives another name from one day to the next needs to be recorded under both.

## The probe page

**It says that the report was not saved.** Reports are saved only while `probe_reports: true` is in the configuration file, and only from your own networks (D120, [probe.md](probe.md)).

## Reporting a problem

The support bundle, on *Settings* → *Help*, holds the settings, counts of the lineup and the log's last lines, without addresses, logins or most of each MAC address. Say what you did, what you expected and what happened, with the bundle, in an issue on GitHub. A security problem is reported privately, as [SECURITY.md](../SECURITY.md) says.
