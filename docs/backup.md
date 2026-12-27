# Backing up and restoring

Overscan keeps everything it needs in a few files:

| File | What it holds |
|---|---|
| `/var/lib/overscan/overscan.db` | The database: sources, the lineup and its edits, devices, favourites, each box's settings and the guide. |
| `/var/lib/overscan/secret.key` | The key that encrypts the sources' addresses and logins in the database (D46). It never changes. |
| `/etc/overscan/overscan.yaml` | The configuration. |
| `/var/lib/overscan/artwork/` | Copies of channels' logos and of films' and series' pictures, which Overscan fetches again if they are lost. Once a day it lets go of those that nothing names any more, such as a channel's old logo or the pictures of a source that was removed, once they are a day old. They take at most 2 GiB, or what `pictures_limit` sets (D182). |
| `/var/lib/overscan/check/` | The clips of the playback check (D70), which ffmpeg makes again if they are lost. |
| `/var/lib/overscan/Recordings/` | The recordings that boxes made (D89), if recording is on. They are not in the database's backups: copy the folder apart to keep them. |
| `/var/lib/overscan/playlists/` and `/var/lib/overscan/guides/` | The playlist files uploaded on *Sources* (D156) and the guides' files uploaded there (D159), each in a folder of its own. They are not in the database's backups: copy the folders apart, or upload the files again after a restore. |
| `/var/lib/overscan/logo-packs/` | The logo packs uploaded on *Sources* (D184), each in a folder of its own. They are not in the database's backups: copy the folder apart, or after a restore put each pack's file in again on its page, which brings its logos back, those that you chose by hand too. |
| `/var/lib/overscan/timeshift/` | The timeshift buffers of what boxes watch (D92), while timeshift is on. Nothing to keep: the server empties it as it starts. |
| `/var/lib/overscan/backups/` | Copies of the database: those made in the admin and with `overscan backup`, those made on the admin's schedule, named `scheduled-…` (D198), and those that the server makes itself before an upgrade changes the database's schema, named `before-upgrade-…` (D117), or before another copy is put back, named `before-restore-…`. |

The paths are those of an installation with `install.sh`; `data_dir`, `key_file` and `recordings_dir` in the configuration can move them. The commands below are run as root, as in [`install-lxc.md`](install-lxc.md): put `sudo` in front of each where it is installed.

## The key file

Copy the key file once and keep the copy apart from the database's backups, for example as a note in a password manager. It is one line of text:

    cat /var/lib/overscan/secret.key

A backup of the database is only as private as its key: whoever has both can read the sources' logins. Without the key, a restored database keeps everything else, and each source's page in *Sources* asks for its address and login again.

## In the admin

*Settings* → *Backups* does all of it without a command (D198):

- **Back up now** copies the database into the backups folder.
- **Back up by itself** does so every night, or every Monday, at four by the server's clock, and keeps the last 7 of those, or as many as you choose. It is off until you turn it on. If the server was off at four, it makes the copy when it next runs. *Home* says when one failed.
- **Download** a copy now and then, to keep it on another machine: the folder is on the same disk as the database.
- **Go back to it** shows what a copy holds, and then puts it in the database's place: Overscan makes a copy of everything as it is, starts again, and asks you to sign in with the password that you had when the copy was made. What is playing stops. If the copy cannot be opened, the database that was there comes back.
- **Go back to one from a file** takes a copy that you downloaded, from this server or from another.

On another server, put the key file there first, as below, or each source asks for its address and login again.

## With a command

    runuser -u overscan -- overscan backup

writes a copy to `/var/lib/overscan/backups/`, named with the date and time in UTC, readable only by the `overscan` user. The copy is consistent even while the server runs. To write it somewhere else, name a file that does not exist yet and that the `overscan` user can write:

    runuser -u overscan -- overscan backup /var/lib/overscan/backups/by-hand.db

Copy the backups off the machine now and then. The server cleans up only its own: the newest three of those made before an upgrade ([upgrading.md](upgrading.md)) and of those made before another was put back stay, and as many of the scheduled ones as you chose. It never removes the others.

## Proxmox

A backup of the whole container (*Backup* in the container's menu, or a scheduled job under *Datacenter → Backup*) holds the database, the key and the configuration together, in snapshot mode too: the database survives a snapshot as it survives a power cut. Such a backup holds the key with the database, so keep it as private as the provider's login.

## Restoring by hand

*Settings* → *Backups* puts a copy back while the server runs. Where the server does not start, or on a new machine:

1. Stop the server:

       systemctl stop overscan

2. Put the copy in place of the database, and remove the files that the old one left beside it:

       install -m 0600 -o overscan -g overscan BACKUP.db /var/lib/overscan/overscan.db
       rm -f /var/lib/overscan/overscan.db-wal /var/lib/overscan/overscan.db-shm

3. On a new machine, put the key file back first, readable only by the `overscan` user:

       install -m 0600 -o overscan -g overscan secret.key /var/lib/overscan/secret.key

4. Start the server, and check its log:

       systemctl start overscan
       journalctl -u overscan -n 20

A copy made by an older version is brought up to date when the server starts. A copy made by a newer version is refused: install that version, or a newer one.
