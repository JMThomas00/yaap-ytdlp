# yt-dlp for YAAP Radio

A source plugin for [YAAP Radio](https://github.com/JMThomas00/yaap): search **YouTube Music**, **YouTube** or
**SoundCloud** from YAAP's library browser, and play what you find on the station like a song from your own shelf.
Songs **stream** by default, nothing kept: SoundCloud songs and live streams play straight from the web; YouTube songs
(YouTube turns other players away) are fetched into temporary space just before they play and forgotten after. Or
**download and keep** them (all of them, or just one: **d** on a song in the library browser), in a folder you choose (with readable names: "Artist - Title [id].m4a"). Either way they
play like your own music: crossfades, talk-ups, the visualizer, and a DJ who introduces them.

**Live streams** (24/7 radios like Lofi Girl) play on until you skip them (Alt+→), with the DJ dropping in over them
now and then, the stream ducked underneath (Settings → Station → Breaks over live streams; `/mute` for none at all).

**Needs** `yt-dlp` and `ffmpeg` on the computer the station runs on.

## Install
In YAAP: **Settings → Plugins**, pick **yt-dlp**, Enter. Or type the repo: `JMThomas00/yaap-ytdlp`.

Each service is its own source in the library browser (Ctrl+L, then `[` / `]`): **YouTube Music** (songs, with clean
artist and album names: a little slower), **YouTube** and **SoundCloud**. 
## Settings
- **Longest song**: longer results (hour-long mixes) are left out.
- **Songs**: stream (nothing kept) or download and keep.
- **Download folder**: chosen in your file dialog; songs there are never deleted.
- **Space for songs**: YAAP's own cache and temporary space (1–20 GB); the oldest go first.

Downloading is for your own listening; respect the sites' terms and the artists.

## Building
`./release.sh` builds the zips into `dist/`; `./release.sh publish` makes the GitHub release.
