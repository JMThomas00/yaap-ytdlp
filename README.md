# yt-dlp for YAAP Radio

A source plugin for [YAAP Radio](https://github.com/JMThomas00/yaap): search **YouTube Music**, **YouTube** or
**SoundCloud** from YAAP's library browser, and play what you find on the station like a song from your own shelf.
Each song is downloaded once (best audio, its artist and title written into the file), kept in the plugin's cache and
handed to the station as a file, so it gets everything your own music does: loudness matching, crossfades, talk-ups,
the visualizer, and a DJ who introduces it.

**Needs** `yt-dlp` and `ffmpeg` on the computer the station runs on.

## Install
In YAAP: **Settings → Plugins**, pick **yt-dlp**, Enter. Or type the repo: `JMThomas00/yaap-ytdlp`.

## Settings
- **Search on**: YouTube Music (songs, with clean artist and album names: a little slower), YouTube, or SoundCloud.
- **Longest song**: longer results (hour-long mixes) are left out.
- **Keep downloads up to**: 1–20 GB; the least recently played are deleted beyond it.

Downloading is for your own listening; respect the sites' terms and the artists.

## Building
`./release.sh` builds the zips into `dist/`; `./release.sh publish` makes the GitHub release.
