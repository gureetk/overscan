# Upgrading

How to move to a newer version of Overscan, what the upgrade keeps, and how to go back. From 1.0 on, an upgrade never loses or changes what a household set up ([D115](decisions.md)).

## What an upgrade keeps

| What | Where, in an installation with `install.sh` | |
|---|---|---|
| The database: sources and their logins, lineups with their edits and rules, groups, accounts and their logins, devices and their pairings, profiles, favourites, resume points, the parental PIN, recordings to come and done, themes, messages and every setting of the admin and of each box | `/var/lib/overscan/overscan.db` | Kept, and brought up to date as the new version starts |
| The key file, which encrypts the sources' addresses and logins | `/var/lib/overscan/secret.key` | Kept as it is |
| The configuration file | `/etc/overscan/overscan.yaml` | Kept as it is: `install.sh` writes one only where there is none |
| Recordings | `/var/lib/overscan/Recordings/`, or `recordings_dir` | Kept as they are |
| Copies of logos and pictures, and the playback check's clips | `/var/lib/overscan/artwork/` and `check/` | Kept; Overscan makes them again if they are lost |
| Timeshift buffers | `/var/lib/overscan/timeshift/` | Emptied as the server starts, as at every start |

An upgrade of the Debian package restarts the service, unless you disabled and stopped it: then it stays that way ([D174](decisions.md)). `install.sh` enables and starts the service each time.

What the household sees stays as it was: a new version turns nothing on by itself, and what it adds starts off, or as things were before.

What scripts, players and boxes use stays as it is too: the configuration file's keys and the environment variables, the commands and their options, the admin's API under `/api/admin/v1/`, the device API under `/api/device/v1/`, the Stalker API as clients use it, and the addresses of the playlists, guides and Xtream login that the outputs serve. Where one has to change, the new version still takes the old form, and this page says so under *Changes*.

## The path from an older version

Go up one release at a time, through each full release in turn: v0.3.0, then v0.4.0, then v0.5.0, then v1.0.0, then v1.1.0, then v1.2.0, and on from there ([D129](decisions.md)). Start each and let it read its sources before you install the next: the log says `database ready … schema=…` once it has brought the database up to date. A version older than v0.3.0, such as v0.1.0, goes to v0.3.0 first; no test covers those older steps, so back up first.

CI checks that path with every change: the oldest full release sets up a household through its own APIs, each newer full release in turn starts on the same data directory, then the new build does, and everything the household set up must still be there and the same ([D118](decisions.md)). It also checks each full release from v0.3.0 on upgraded straight to the newest, so a household that skips releases keeps its data too, and so do the newest pre-release's; the path one release at a time is the one to follow.

The database's schema has a version, which the log gives as the server starts (`database ready … schema=42`):

| Release | Schema |
|---|---|
| v0.3.0 | 30 |
| v0.4.0 | 35 |
| v0.5.0 | 42 |
| v1.0.0 | 43 |
| v1.1.0 | 47 |
| v1.2.0 | 52 |

A version refuses a database whose schema is newer than it knows, and says so in its log, so an older version cannot open a database once a newer one has upgraded it. That is what the backup below is for.

## Before upgrading

Nothing is needed: before the new version changes the database's schema, it copies the database into the `backups` folder beside it ([D117](decisions.md)):

    /var/lib/overscan/backups/before-upgrade-20270115-093000-schema42.db

The name says when the copy was made, in UTC, and which schema it has. Overscan keeps the newest three such copies and removes older ones; it never touches those that you make. If the copy cannot be made, for example because the disk is full, the server does not start, and leaves the database as it was: free some room and start it again. An upgrade that leaves the schema as it was makes no copy.

The copy holds the database only. Keep a copy of the key file apart from it, once, as [backup.md](backup.md) says, and copy the recordings folder yourself if you want to keep the recordings safe.

## Upgrading

- **A Proxmox container or another Debian system:** unpack the new release's archive and run its `install.sh` as root ([install-lxc.md](install-lxc.md)). It replaces the binary and the systemd unit, keeps the configuration and the data, and restarts the server. With the Debian package, install the new one: `apt install ./overscan_<version>_<arch>.deb` does the same.
- **Docker:** unpack the new archive anywhere and run `docker compose up -d --build` in it, or, with the published image, change its tag in `compose.yaml` to the new release's and run `docker compose up -d` ([install-docker.md](install-docker.md)). The new container takes over the same volume.

Then check the log for the version and the database:

    journalctl -u overscan -n 20

It says `starting version=…`, `backed up the database before upgrading its schema` when the schema changes, `applied database migration` for each step, and `database ready`.

## Going back

To go back to the version you had, in a Proxmox container or another Debian system:

1. Stop the server: `systemctl stop overscan`.
2. Put the older version's binary in place, from its unpacked archive: `install -m 0755 overscan /usr/local/bin/overscan`.
3. Restore the copy made before the upgrade, the one whose name has the older version's schema, as [backup.md](backup.md) says under *Restoring by hand*: put it in place of `overscan.db`, and remove `overscan.db-wal` and `overscan.db-shm`.
4. Start the server: `systemctl start overscan`.

With Docker, restore the copy into the volume as [install-docker.md](install-docker.md) says, then run `docker compose up -d --build` in the older archive's folder, or set the older release's tag of the published image and run `docker compose up -d`.

What changed after the upgrade, such as a channel renamed or a recording made, is not in the copy. Recordings made after the upgrade stay in the recordings folder, but the restored database does not list them.

## Changes

What changed in a way that could matter to a script or a player, and what the new version does with the old form:

- **1.0: the probe page's reports.** The probe page ([probe.md](probe.md)) saves its reports only while `probe_reports: true` is in the configuration file, or `OVERSCAN_PROBE_REPORTS=true` in the environment, and only from the server's own networks (D120). Before 1.0, it saved them from anyone. Without it, the page still runs and shows its results, and says that the server did not save the report.
- **1.0: the systemd unit's system calls.** The unit that `install.sh` and the Debian package install lets the server, and the ffmpeg it runs, make only the system calls that ordinary services make (D126). A drop-in of your own, made with `systemctl edit overscan`, that runs something needing others can widen the list with a `SystemCallFilter=` line of its own.
- **1.5: a box is paired only by its code.** `overscan devices approve <MAC>`, and approving a MAC address in the admin or through the admin's API, approve the device and pair nothing (D165). Before 1.5, a box approved by its MAC address was paired when it first loaded the page. A box that is paired stays paired. One that was approved by its MAC address and has not loaded the page since shows a code at its next start: approve that code. A script that approved boxes by MAC address approves them by the code instead, which `overscan devices list` and the admin's API give. Stalker clients are approved by MAC address, as before.
- **1.5: the content type of a stream.** A player gets the content type that a stream's or a film's source names only when it names video, sound, or a stream's playlists and subtitles. Anything else, and content that the source does not name, arrives as `application/octet-stream`, and every answer with a stream carries `X-Content-Type-Options: nosniff` and a content security policy that runs no script; a film opened in a browser's tab still plays under it. Before 1.5, a player got whatever type the source named. Players go by what a stream holds, so nothing should play differently; a script that read the type of such an answer reads `application/octet-stream` now.
- **1.5: a channel's link plays one stream at a time.** A request for the link of a channel that a box or a Stalker client was given, while an earlier request for that link still plays, ends the earlier one and then plays (D166). Before 1.5, both played and counted as one stream, each on a connection to the source or, for a box that pauses live TV and for a screen on the shared tuner, as a reader of its own of the channel's buffer. A player that connects again, or that opens its link a second time as it starts, plays as before, on one connection. A link that was copied to a second player plays on the one that asked last: each player needs a link of its own. Players that use an account's playlist or Xtream login are not affected: their addresses work as before.
- **1.5: a source kept to public addresses uses no proxy.** A source with *Public addresses only* on (D121) reaches its provider directly, whatever `HTTP_PROXY`, `HTTPS_PROXY` or `NO_PROXY` say where the server runs. Before 1.5, its requests went through that proxy, and the check then saw the proxy's address and not the one that was fetched. If the server can reach the internet only through a proxy, leave the setting off for those sources. The setting also refuses a few more ranges of special addresses than before, among them the deprecated site-local range `fec0::/10` and the Teredo range; a provider is unlikely to use any of them.
- **1.5: a player's requests for a film go on with one session.** A player of an account's playlist or Xtream login, or a Stalker client, that asks again for a film or an episode that it plays as it is, while an earlier request still plays, ends the earlier one and goes on with it, as a box does (D171). Before 1.5, each request played side by side on a session of its own, kept for six hours after it stopped. A player that connects again, as it does at a seek, plays as before, on one connection. A player that reads two parts of one film at once sees the first end when it asks for the second. A device keeps at most 16 stopped sessions of films, episodes and past programmes besides its newest.
- **1.5: a request ends when its player has taken nothing for a minute.** A stream, a film, a past programme or a segment that a player does not read for a minute ends, and its source's connection closes and its place at the limits is given back (D172). Before 1.5, it ended when the system gave up on the connection, about a quarter of an hour on. A player that pauses by no longer reading, for more than a minute, must ask again to go on, as most do; a film's session stays, a channel's ends 30 seconds after its request does, and a box that pauses live TV keeps its buffer with the pause. A playlist, a guide or a list that a player downloads ends in the same way, and an account's players read two guides at a time, so a third player's starts when one of the others is done.
- **1.5: a placeholder is no poster.** A film or series whose only poster is one that at least ten of its source's films, or of its series, share now has none on boxes and in players, which show its name instead; one that its source's details name takes its place once the title has been opened. Boxes' shelves and players' lists show the same poster as the opened title (D179).
- **1.5: a picture that cannot be had says why.** Boxes and players got 404 for each. They now get 404 for a picture that is gone, 403 for one that its server refuses or that is no picture, and 503 for one whose server is busy or cannot be reached (D180). Boxes show the title's or the channel's name for each, as before.
- **1.5: the copies of pictures take at most 2 GiB.** Players of the Xtream output get larger posters and wide pictures, and Overscan's copies of pictures now have a limit, which `pictures_limit` changes: those that no device has asked for the longest go first, and are fetched again if a device asks (D182).
- **2.0: the admin's pages have moved.** The admin has seven tabs, and pages are where D187 says: *Settings* is nine pages, recordings have a tab, and the household's end date is on its page in *People*. The old addresses `/admin/settings` and `/admin/transcoding` still open the pages that took their place. *Channels* is one place for playlists, categories, rules and the channels made here (D188): a lineup is a *playlist* there, its groups are its *categories*, what was *Backups* in a channel's panel is *If it fails*, and *Transcoding* is *Convert*. *People* has a page for each person, which the API and the command line call an account (D190): their devices, with what each plays, what they get, and what a TV app asks for. *Add* → *A device* lets in those that wait, messages are at *Message the TVs*, what was *Outputs for players* is *TV apps*, and `/admin/devices` and `/admin/accounts` open the household's page. *Sources* has a page for each source, for each guide of your own and for each logo pack, and one each for every channel's guide and logo (D191): `/admin/guides` and `/admin/logos` open the last two, a source's settings are lines that save as you choose them, and what was *Refresh* or *Read now* is *Read it now*. What a read added or took away is known from the first read after the upgrade that changes something. *Home* names what needs you, and what is on along the hours (D189); the requests that Overscan did not understand and the support bundle are on *Settings* → *Help*. The admin's API only gained fields, so scripts that use it need no change; one that posted to the admin's own forms, which were never meant for scripts, finds the household's end date at `/admin/accounts/1/expiry`.
- **A Stalker portal's films and series in the Xtream output.** Players with an Xtream login can now get a portal's films and series, which were left out before. Nothing changes until you pick categories for them: on the portal's page in *Sources*, *TV apps* → *Pick* (D204).
