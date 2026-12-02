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

## Browsing
Each service is its own tab in the library browser (Ctrl+L, then `[` / `]`), with pages like the shelf's and
Spotify's, in the same five layouts (Alt+1–5) and with the same keys (1 the sidebar, 2 recent searches, 3 search,
4 the page, 5 the queue, 6 an artist's Popular songs; Enter opens or plays next, `p`/`s` add, `P`/`S` replace):

- **YouTube Music**: a start page (new albums and singles, trending songs, top artists), New releases and Charts; a
  search in sections (Songs, Artists, Albums, Playlists); artists (Popular, Albums, Singles & EPs, fans also like),
  albums and playlists. These come from YouTube Music's own web API (about half a second a page, no sign-in); songs
  still play through yt-dlp.
- **YouTube**: a search in Videos, Playlists and Channels; channels (their videos and playlists) and playlists.
- **SoundCloud**: a search in Tracks and Artists; an artist's tracks and sets. Songs a label has locked (DRM) can't
  play outside SoundCloud and are left out of sets.

The sidebar keeps your recent searches for each tab; YouTube's and SoundCloud's start page is your last search again.
An album, playlist or artist can be queued whole (an artist: their albums, oldest first).

## Settings
- **Longest song**: longer results (hour-long mixes) are left out.
- **Songs**: stream (nothing kept) or download and keep.
- **Download folder**: chosen in your file dialog; songs there are never deleted.
- **Space for songs**: YAAP's own cache and temporary space (1–20 GB); the oldest go first.

Downloading is for your own listening; respect the sites' terms and the artists.

## Building
`./release.sh` builds the zips into `dist/`; `./release.sh publish` makes the GitHub release.
