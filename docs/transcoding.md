# Transcoding

Overscan sends a channel as its source sends it, unless something says to make it anew: a device's or an account's output profile, or what the household sets on live TV, a group or a channel. It sends a film or an episode to a box as its source sends it, unless the box cannot play its video, or what the household sets on films and series, a shelf or a title says otherwise. This page says how to set that up, and how to let Overscan use the server's graphics. [guide.md](guide.md) says where each setting is; the decisions behind it are D73, D110, D146 to D151 and D206 in [decisions.md](decisions.md).

## Profiles

A profile says what a transcode makes. Overscan has some of its own, which never change:

| Profile | Makes | Needs, in software |
| --- | --- | --- |
| *source* | the stream as its source sends it | nothing |
| *h264-720p*, *h264-1080p* | H.264 up to that size, at most 3 or 6 Mbit/s, which plays nearly everywhere | libx264 |
| *hevc-1080p* | HEVC up to 1080p, at most 5 Mbit/s | libx265 |
| *hevc-4k* | HEVC up to 4K, at most 16 Mbit/s | libx265, and far more processor than most servers have |
| *hevc-4k-10bit* | the same at 10 bits, which keeps HDR | libx265 that makes 10 bits, and more processor still |

The last three came with D206. A profile that you made before by one of their names is still yours, and is the one that the name means; Overscan's own shows once yours is renamed or removed. *Settings* → *Converting* → *Make a profile* makes others, of:

- a codec: H.264, which plays nearly everywhere, or HEVC, which takes about half the bit rate for the same picture, and far more of a processor to make;
- a largest size: the source's, or at most 4K (3840×2160), 1440p, 1080p, 720p or 576p; a picture is never made larger, except on [a channel of your own](channels.md), whose picture is always the profile's size;
- a quality, high, medium or low, and, for a slow network, a highest bit rate;
- the pictures a second: as the source sends them, which makes a picture of each half of an interlaced picture (50 a second from a 25-a-second channel), or at most 30, which takes about half the work;
- deinterlacing of a picture that is interlaced, and HDR made SDR. Overscan learns whether a channel is interlaced the first time that it plays, and from then on a channel that is not keeps the pictures a second that it has, where the filter would say that there are twice as many;
- 10 bits a colour sample, with HEVC only (*HDR and 10 bits*, below);
- the sound: the first track as AAC in stereo or as Dolby Digital, or every track as the source sends it.

Accounts and devices choose profiles on their own pages, as before. What Overscan chooses by itself, for a film that a box cannot play, is always H.264 up to 1080p.

### 4K

4K is four times the picture of 1080p. On four cores of a cloud machine, ffmpeg made a 4K stream HEVC up to 1080p at 1.2 times the speed that it plays at, up to 1440p at 0.7 times, and at 4K at 0.4 times, or 0.3 at 10 bits, with 1.5 to 2.4 GB of memory ([testing.md](testing.md)). A live channel needs 1.0. So set 4K where the server has graphics that make HEVC, which Intel's do from Skylake on, and at 10 bits from Kaby Lake on (some with the non-free driver alone), or try it on one channel and see on *Home* whether it keeps up. At most 30 pictures a second halves the work of a channel at 50 or 60.

HEVC above 1080p, and at 10 bits, is marked for the Main tier, and for level 5.1 at the most up to 60 pictures a second, so that a device that plays 4K takes it.

### HDR and 10 bits

HDR is made for 10 bits a colour sample. Three ways to treat it:

- **Keep it:** *hevc-4k-10bit*, or a profile with *10 bits* ticked and *Make an HDR picture SDR* not. The picture keeps its curve (HDR10's or HLG's) and its colours. The mastering display's levels go along where ffmpeg passes them on, which version 8.0 does and 6.1 does not; Dolby Vision's and HDR10+'s own data may be lost, and such a picture then plays as plain HDR10 where it holds one.
- **Make it SDR:** *Make an HDR picture SDR* ticked, for a screen without HDR. Films' transcodes do it, and live channels' only on graphics that can.
- **At 8 bits, without making it SDR:** it stays HDR, but skies and shadows show bands. Live channels in software come out so with any 8-bit profile.

The device must play HEVC at 10 bits, as most that show 4K do. H.264 at 10 bits is not offered, since few devices play it. A server that cannot make 10 bits, on its graphics or with its ffmpeg, sends the stream as its source sends it, and the log says `needs="libx265 at 10 bits"`; the profiles on *Converting* say so too.

## What is transcoded

Live TV as a whole (*Settings* → *Converting*), a group (*Convert*, in its category's settings in *Channels*) and a channel (its panel, or *More* for the ticked channels) are each:

- *as needed*: a device's or account's profile decides, as before;
- *always*, with a profile: devices and players that would get the channel as its source sends it get it transcoded; a device or account whose own profile transcodes keeps its own, since it says what the device can take;
- *never*: every device gets it as its source sends it, whatever its profile.

The narrowest setting wins: a channel's over its group's, and a group's over live TV's. A channel's setting belongs to the channel at its source, so it holds in every lineup. Recordings, and `overscan debug channel`, always get the source's stream.

Every transcode takes one of a number at a time, and a stream that finds none free plays as its source sends it; the log says so. A device that changes channel starts the next transcode before it ends the one that it leaves, so the server may run its number and one for a moment (D169). In software, that number is *Conversions at once, on the processor* there, which films and series share. On graphics, it is the *Graphics* card's.

Players that get a channel as HLS ([outputs.md](outputs.md), *HLS for players*) share its transcode: one for each channel and profile, however many of them watch, which takes one of the number at a time and ends with its last player. Each box and each player that gets one stream has a transcode of its own (D155).

## Films and series

Films and series as a whole (*Settings* → *Converting* → *Films and series*), a shelf (*Convert*, in its settings in the *Library*) and a title (*Convert*, in its panel, or in the bar of ticked titles) are each:

- *as needed*: a film or an episode whose video the box cannot play, as its playback check says, is transcoded to H.264: by a Jellyfin source's own transcoder where *Let Jellyfin convert its own films* is on, and else by Overscan's ffmpeg where *Conversions at once, on the processor* or the graphics allow; as before;
- *always*, with a profile: the box, the players and the Stalker clients get it transcoded with the profile, whether or not they could play it as it is. Its sound goes as the profile says, as far as the box plays it: AAC where the box plays AAC, and else Dolby Digital;
- *never*: Overscan's ffmpeg does not transcode its video, even where the box may not play it; the log says so. A Jellyfin server still transcodes it where *Let Jellyfin transcode* is on, and its sound is still converted where *Convert sound a box cannot play* is on.

The narrowest setting wins: a title's over its shelf's, and a shelf's over that of every film and series. A series' episodes follow it. A title kept on a shelf that merges categories of several sources takes that shelf's setting.

Players through the Xtream output, and Stalker clients, get a title transcoded only where its setting says *always*; otherwise they get it as its source sends it, as before. They seek in a film by asking for a range of its bytes, not for a time, so their transcode runs at a constant bit rate, which ties each byte to a time: they can seek, resume and jump in it as in a file. The rate is the profile's highest bit rate, or one that suits the picture's size where it has none, with the sound and a little more; quiet scenes are padded up to it, so such a transcode takes that much of the network all the way through. On the graphics, only where their test found that they keep a bit rate for the profile's codec (the *Graphics* card says so); otherwise in software. A transcode that cannot keep a rate, or of a file whose length Overscan does not know, plays from its start, without seeking, and the log says so. An account's own profile, under *Live streams*, is for live channels only.

A film transcoded on the graphics takes one of their number at a time; when they are full, it is transcoded in software where its number allows, and when it cannot start at all, the box says that the server is busy. Where the graphics fail to start a film, Overscan tries again decoding it in software, then transcodes it in software.

## Channels of your own

A channel of your own ([channels.md](channels.md)) is always transcoded, with the profile and the pictures a second that its page sets, whatever a device's or an account's profile says: one transcode for each channel that is watched, however many screens watch it, which takes one of the number at a time, on the graphics where they make the profile's codec and have room, else in software. A channel that finds none free does not start, and the log says so; it never plays its files as they are, since its form would change from one programme to the next.

## Smoothness

A transcode that cannot keep up with its stream stutters on the screen for as long as it plays. *Home* shows how fast each one goes, as seconds of video made each second: about *1.00x* keeps up. Below that for half a minute, while the stream waits to go in, it shows *Falls behind*, and the log says `ffmpeg transcodes a live stream more slowly than it comes`. A smaller size, at most 30 pictures a second, H.264 rather than HEVC, or the graphics take less of the processor.

## Graphics

Where the server has graphics that VA-API drives, which covers Intel graphics from Broadwell on and AMD graphics, ffmpeg can transcode on them, which takes far less of the processor. NVIDIA graphics are not used yet.

When it starts, Overscan tests what the graphics can do, with pictures that ffmpeg makes and never a channel: which codecs they make, HEVC at 8 and at 10 bits, in which mode, and whether they keep to a bit rate; which codecs they decode; and whether they deinterlace, scale, at 10 bits too, and map HDR10 to SDR. *Settings* → *Converting* → *Graphics* says what it found, step by step, and *Test again* tests again, after a change to the server. On the command line, `overscan gpu`, run as the user that the server runs as, does the same test and prints it.

Then:

- a profile whose codec the graphics make is transcoded on them, up to the card's number at a time, 2 at first;
- where they also deinterlace and scale, the pictures go through those filters on them; where they also decode the stream's codec, as its channel last showed it, the pictures stay on them from decoding to encoding;
- a live HDR10 picture is made SDR, where the profile says so and the graphics can, once its channel has shown that it is HDR10;
- graphics that keep no bit rate, as some do only in low-power mode, keep a constant quality, and a profile's highest bit rate holds only in software.

What the graphics cannot do, the processor does:

- a stream that finds the graphics busy is transcoded in software, where the number in software allows, and otherwise plays as its source sends it;
- a transcode that fails to start on the graphics tries again with decoding in software, then in software, then plays as its source sends it; the log says why, with ffmpeg's last words;
- a transcode that stops part way while the graphics decode starts again at once with decoding in software, and that channel is decoded in software until the graphics are tested again.

### Giving Overscan the graphics

The graphics are the render device `/dev/dri/renderD128` (or `renderD129`, and so on, with more than one). The `gpu` setting in the configuration file chooses one, or `off` turns the graphics off; `auto`, the default, takes the first that Overscan can open.

Overscan must be able to open it, and VA-API must have a driver for the graphics:

- **The driver.** On Debian and Ubuntu, `intel-media-va-driver` for Intel graphics from Broadwell on (`intel-media-va-driver-non-free` adds encoding on some older ones), or `mesa-va-drivers` for AMD graphics; the Debian package suggests them. On Intel graphics from Alder Lake on, encoding at a bit rate in low-power mode needs the GPU's HuC firmware, which the kernel loads from `firmware-misc-nonfree` (or the distribution's `linux-firmware`) where it is installed; without it, Overscan finds that the graphics keep no bit rate, and keeps a constant quality instead.
- **The group.** The user that runs Overscan must be in the group that owns the device, usually `render`.
- **The service's sandbox.** The systemd unit hides physical devices (`PrivateDevices=yes`). A drop-in, `overscan-gpu.conf`, gives the service the graphics' devices and the `render` group, and leaves every other device closed to it where systemd can filter devices (D149).

With the release archive, `./install.sh --gpu` does all three: it installs the drop-in as `/etc/systemd/system/overscan.service.d/gpu.conf`, adds the `overscan` user to `render`, and installs the driver for the render device's maker. Upgrades keep it; `./install.sh --no-gpu` removes it.

With the Debian package, which holds the drop-in as `/usr/share/overscan/gpu.conf`:

    sudo apt install intel-media-va-driver     # or mesa-va-drivers, for AMD graphics
    sudo usermod -aG render overscan
    sudo install -D -m 0644 /usr/share/overscan/gpu.conf /etc/systemd/system/overscan.service.d/gpu.conf
    sudo systemctl daemon-reload && sudo systemctl restart overscan

`apt purge overscan` removes it again.

The log then says `graphics tested for ffmpeg to transcode on`, with what they do; `no graphics for ffmpeg to transcode on` says why not. `runuser -u overscan -- overscan gpu` tests them again and prints it.

**In a Proxmox container**, the host passes the device to it first: [install-lxc.md](install-lxc.md#graphics) says how. **With Docker**, [install-docker.md](install-docker.md#graphics) does.

## When it goes wrong

[troubleshooting.md](troubleshooting.md) has the log's lines and what they mean.
