// yaap-ytdlp: a YAAP Radio source plugin. YouTube Music, YouTube and SoundCloud, each a tab in the library browser
// with pages like the shelf's and Spotify's (a search in sections; artists, albums, playlists, channels, sets). A song
// the station wants to play goes through yt-dlp: streamed, or downloaded once (best audio, its title and artist
// written into the file) and handed to the station as a file, so it plays like a song from the shelf.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JMThomas00/yaap/sdk"
)

type plugin struct {
	mu       sync.Mutex
	settings map[string]string
	cache    string
	data     string                 // the plugin's own folder (recent searches)
	busy     map[string]*sync.Mutex // one download per song at a time
	artists  map[string]*artistPage // YouTube Music artists lately opened (their second page needs the first)
	recentMu sync.Mutex
	searches map[string]cachedPage // searches lately made (ten minutes)
}

func main() {
	p := &plugin{settings: map[string]string{}, busy: map[string]*sync.Mutex{}}
	sdk.Serve(sdk.Plugin{
		Hello: func(ctx context.Context, h sdk.Hello) (sdk.Welcome, error) {
			p.mu.Lock()
			p.settings, p.cache, p.data = h.Settings, h.CacheDir, h.DataDir
			p.mu.Unlock()
			v, err := exec.CommandContext(ctx, "yt-dlp", "--version").Output()
			if err != nil {
				return sdk.Welcome{}, errors.New("yt-dlp isn't installed (it's in most package managers: yt-dlp)")
			}
			sdk.Status("yt-dlp " + strings.TrimSpace(string(v)) + " · " + p.cacheWords())
			return sdk.Welcome{Protocol: sdk.Protocol, Provides: []string{"search", "resolve", "browse"}, Sources: []sdk.Source{
				{ID: "music", Name: "YouTube Music", Pages: true}, {ID: "youtube", Name: "YouTube", Pages: true}, {ID: "soundcloud", Name: "SoundCloud", Pages: true}}}, nil
		},
		Settings: func(ctx context.Context, s map[string]string) error {
			p.mu.Lock()
			p.settings = s
			p.mu.Unlock()
			return nil
		},
		Search:  p.search,
		Resolve: p.resolve,
		Browse:  p.browse,
	})
}

func (p *plugin) get(k, def string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v := p.settings[k]; v != "" {
		return v
	}
	return def
}

// ---------- search ----------

type entry struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	URL        string   `json:"url"`
	WebURL     string   `json:"webpage_url"`
	Duration   float64  `json:"duration"`
	Channel    string   `json:"channel"`
	Uploader   string   `json:"uploader"`
	Artists    []string `json:"artists"`
	Track      string   `json:"track"`
	Album      string   `json:"album"`
	ViewCount  int64    `json:"view_count"`
	Thumbnails []struct {
		URL   string `json:"url"`
		Width int    `json:"width"`
	} `json:"thumbnails"`
	IEKey            string `json:"ie_key"`
	LiveStatus       string `json:"live_status"`
	UploaderURL      string `json:"uploader_url"`
	ChannelFollowers int64  `json:"channel_follower_count"`
	Count            int    `json:"playlist_count"`
}

func (e entry) live() bool { return e.LiveStatus == "is_live" || e.LiveStatus == "is_upcoming" }

func (p *plugin) search(ctx context.Context, q sdk.SearchRequest) ([]sdk.Item, error) {
	limit := max(1, min(q.Limit, 30))
	var target string
	where := q.Source
	if where == "" {
		where = "music"
	}
	if where == "music" { // YouTube Music's own search: names, albums and lengths in one answer
		if items, err := ytmSearch(ctx, q.Query, ytmFilters[0].params); err == nil && len(items) > 0 {
			items = p.shortEnough(items)
			if len(items) > limit {
				items = items[:limit]
			}
			return items, nil
		}
	}
	switch where {
	case "soundcloud":
		target = fmt.Sprintf("scsearch%d:%s", limit, q.Query)
	case "youtube":
		target = fmt.Sprintf("ytsearch%d:%s", limit, q.Query)
	default:
		target = "https://music.youtube.com/search?q=" + url.QueryEscape(q.Query) + "#songs"
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "yt-dlp", "--flat-playlist", "-J", "--playlist-end", strconv.Itoa(limit),
		"--no-warnings", target).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("yt-dlp: %s", firstLine(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("yt-dlp: %v", err)
	}
	var res struct {
		Entries []entry `json:"entries"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("yt-dlp gave something unexpected: %v", err)
	}
	if where == "music" { // YouTube Music's list has titles only: look each one up, five at a time
		enrich(ctx, res.Entries)
	}
	longest, _ := strconv.Atoi(p.get("longest", "20"))
	var items []sdk.Item
	for _, e := range res.Entries {
		if !e.live() && e.Duration > 0 && longest > 0 && e.Duration > float64(longest*60) {
			continue
		}
		link := e.WebURL
		if link == "" {
			link = e.URL
		}
		if link == "" {
			continue
		}
		artist, title := split(e)
		it := sdk.Item{ID: link, Kind: "track", Title: title, Artist: artist, Album: e.Album, Duration: e.Duration}
		if len(e.Thumbnails) > 0 {
			sort.Slice(e.Thumbnails, func(i, j int) bool { return e.Thumbnails[i].Width > e.Thumbnails[j].Width })
			it.Art = e.Thumbnails[0].URL
		}
		if e.ViewCount > 0 {
			it.Note = views(e.ViewCount)
		}
		if e.live() {
			it.Live, it.Note = true, "live"
		}
		items = append(items, it)
		if len(items) >= limit {
			break
		}
	}
	return items, nil
}

// enrich fills in artist, album and length for each entry (yt-dlp -j on its page), a few at once.
func enrich(ctx context.Context, es []entry) {
	sem := make(chan struct{}, 5)
	var wg sync.WaitGroup
	for i := range es {
		wg.Add(1)
		go func(e *entry) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			link := e.WebURL
			if link == "" {
				link = e.URL
			}
			out, err := exec.CommandContext(ctx, "yt-dlp", "-j", "--skip-download", "--no-playlist", "--no-warnings", link).Output()
			if err != nil {
				return
			}
			var full entry
			if json.Unmarshal(out, &full) == nil {
				full.WebURL, full.URL = link, link
				*e = full
			}
		}(&es[i])
	}
	wg.Wait()
}

var noise = regexp.MustCompile(`(?i)\s*[\(\[](official( music| lyric)? video|official audio|(official )?visuali[sz]er|lyrics?( video)?|audio|hd|hq|4k|music video|remastered( \d{4})?)[\)\]]`)

// split finds the artist and title: the site's own (YouTube Music), "Artist - Title", or the channel.
func split(e entry) (artist, title string) {
	title = strings.TrimSpace(noise.ReplaceAllString(e.Title, ""))
	if e.Track != "" {
		title = e.Track
	}
	if len(e.Artists) > 0 {
		return strings.Join(e.Artists, ", "), title
	}
	for _, dash := range []string{" - ", " – ", " — "} {
		if a, t, ok := strings.Cut(title, dash); ok && e.Track == "" {
			return strings.TrimSpace(a), strings.TrimSpace(t)
		}
	}
	ch := e.Channel
	if ch == "" {
		ch = e.Uploader
	}
	return strings.TrimSuffix(ch, " - Topic"), title
}

func views(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB views", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM views", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.0fK views", float64(n)/1e3)
	}
	return fmt.Sprintf("%d views", n)
}

// ---------- resolve: stream it, or fetch it ----------

var unsafe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

type info struct {
	entry
	ID       string `json:"id"`
	MediaURL string `json:"url"`
}

// lookup is what yt-dlp knows about a link, with the address of its best audio.
func lookup(ctx context.Context, link string) (info, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "yt-dlp", "-j", "--no-playlist", "--no-warnings",
		"-f", "bestaudio[ext=m4a]/bestaudio/best", link).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return info{}, fmt.Errorf("yt-dlp: %s", firstLine(string(ee.Stderr)))
		}
		return info{}, fmt.Errorf("yt-dlp: %v", err)
	}
	var in info
	if err := json.Unmarshal(out, &in); err != nil {
		return info{}, errors.New("yt-dlp gave something unexpected")
	}
	in.WebURL = link
	return in, nil
}

// resolve hands the station something to play. Live streams and SoundCloud songs play straight from the web
// (nothing saved). YouTube songs can't (YouTube turns players other than its own away), so in "stream" mode they're
// fetched into temporary space just before they play and forgotten after; in "download" mode they're kept, in the
// folder chosen in the settings.
func (p *plugin) resolve(ctx context.Context, r sdk.ResolveRequest) (sdk.Playable, error) {
	if !strings.HasPrefix(r.ID, "https://") {
		return sdk.Playable{}, errors.New("not a link this plugin made")
	}
	keep := r.Keep || p.get("mode", "stream") == "download" // r.Keep: d in the library browser
	if keep {                                               // kept already? (no lookup needed: the file has the names)
		if id := videoID(r.ID); id != "" {
			p.mu.Lock()
			dir := p.cache
			if f := p.settings["folder"]; f != "" {
				dir = f
			}
			p.mu.Unlock()
			if have, _ := filepath.Glob(filepath.Join(dir, "*["+glob(id)+"].*")); len(have) > 0 && !strings.HasSuffix(have[0], ".part") {
				now := time.Now()
				_ = os.Chtimes(have[0], now, now)
				return sdk.Playable{Path: have[0]}, nil // the station reads the names from its tags
			}
		}
	}
	in, err := lookup(ctx, r.ID)
	if err != nil {
		return sdk.Playable{}, err
	}
	artist, title := split(in.entry)
	it := sdk.Item{ID: r.ID, Kind: "track", Title: title, Artist: artist, Album: in.Album, Duration: in.Duration}
	if in.live() {
		if r.Keep {
			return sdk.Playable{}, errors.New("live streams can't be downloaded (they never end)")
		}
		it.Title = liveDate.ReplaceAllString(it.Title, "") // yt-dlp puts today's date and time on a live title
		if in.MediaURL == "" {
			return sdk.Playable{}, errors.New("that live stream has no address to play")
		}
		it.Live, it.Duration = true, 0
		return sdk.Playable{URL: in.MediaURL, Item: it}, nil
	}
	if !keep && strings.Contains(r.ID, "soundcloud.com") && in.MediaURL != "" {
		return sdk.Playable{URL: in.MediaURL, Item: it}, nil
	}
	p.mu.Lock()
	dir := filepath.Join(p.cache, "temporary")
	if keep {
		dir = p.cache
		if f := p.settings["folder"]; f != "" {
			dir = f
		}
	}
	key := unsafe.ReplaceAllString(in.ID, "_")
	if key == "" {
		key = unsafe.ReplaceAllString(r.ID, "_")
	}
	lock := p.busy[key]
	if lock == nil {
		lock = &sync.Mutex{}
		p.busy[key] = lock
	}
	p.mu.Unlock()
	lock.Lock()
	defer lock.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return sdk.Playable{}, fmt.Errorf("can't use %s: %v", dir, err)
	}
	defer p.tidy()
	// Already here? Files are named "<artist> - <title> [<id>].<ext>", so the id finds them.
	if have, _ := filepath.Glob(filepath.Join(dir, "*["+glob(key)+"].*")); len(have) > 0 {
		for _, f := range have {
			if !strings.HasSuffix(f, ".part") && !strings.HasSuffix(f, ".ytdl") {
				now := time.Now()
				_ = os.Chtimes(f, now, now) // the tidy-up keeps it longest
				return sdk.Playable{Path: f, Item: it}, nil
			}
		}
	}
	name := cleanName(artist + " - " + title)
	if artist == "" {
		name = cleanName(title)
	}
	tmpl := filepath.Join(dir, name+" ["+key+"].%(ext)s")
	if keep {
		sdk.Status("Downloading " + title + "…")
	} else {
		sdk.Status("Fetching " + title + "…")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	var out []byte
	for try := 0; try < 3; try++ { // YouTube refuses now and then (HTTP 403); a moment later it usually doesn't
		if try > 0 {
			sdk.Status(fmt.Sprintf("Fetching %s… (try %d)", title, try+1))
			time.Sleep(time.Duration(try*2) * time.Second)
		}
		out, err = exec.CommandContext(ctx, "yt-dlp", "--no-playlist", "--no-warnings", "--retries", "3",
			"--fragment-retries", "3", "-f", "bestaudio[ext=m4a]/bestaudio/best", "-x", "--audio-quality", "0",
			"--embed-metadata", "--match-filter", "!is_live & live_status!=is_upcoming",
			"-o", tmpl, "--print", "after_move:filepath", r.ID).Output()
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		sdk.Status("Couldn't get " + title)
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return sdk.Playable{}, fmt.Errorf("yt-dlp: %s", firstLine(string(ee.Stderr)))
		}
		return sdk.Playable{}, fmt.Errorf("yt-dlp: %v", err)
	}
	path := strings.TrimSpace(lastLine(string(out)))
	if path == "" {
		return sdk.Playable{}, errors.New("that's a live stream that hasn't started")
	}
	if _, err := os.Stat(path); err != nil {
		return sdk.Playable{}, errors.New("yt-dlp didn't say where it put the song")
	}
	if artist != "" { // the station reads the file's tags: make them the clean names
		retag(path, artist, title)
	}
	sdk.Status("Ready · " + p.cacheWords())
	return sdk.Playable{Path: path, Item: it}, nil
}

var liveDate = regexp.MustCompile(`\s+\d{4}-\d{2}-\d{2} \d{2}:\d{2}$`)

// videoID is a YouTube link's v= (the id its files are named with), or "".
func videoID(link string) string {
	u, err := url.Parse(link)
	if err != nil || !strings.Contains(u.Host, "youtube.com") {
		return ""
	}
	return unsafe.ReplaceAllString(u.Query().Get("v"), "_")
}

var badName = regexp.MustCompile(`[/\\:*?"<>|\x00-\x1f]+`)

// cleanName is a title safe as a file name.
func cleanName(s string) string {
	s = strings.TrimSpace(badName.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}

// glob escapes the pattern characters in an id.
func glob(s string) string {
	return strings.NewReplacer("[", "[[]", "]", "[]]", "*", "[*]", "?", "[?]").Replace(s)
}

// retag writes the clean artist and title into the file (a copy, swapped in), so the station shows them.
func retag(path, artist, title string) {
	tmp := path + ".tag" + filepath.Ext(path)
	if exec.Command("ffmpeg", "-nostdin", "-v", "error", "-y", "-i", path, "-map", "0:a", "-c", "copy",
		"-metadata", "artist="+artist, "-metadata", "title="+title, tmp).Run() == nil {
		_ = os.Rename(tmp, path)
	} else {
		_ = os.Remove(tmp)
	}
}

// tidy: temporary fetches go after six hours (they've played by then) or beyond the size limit, oldest first; kept
// songs in YAAP's own cache beyond the limit too. Songs in a folder you chose are yours: never deleted.
func (p *plugin) tidy() {
	gb, _ := strconv.ParseFloat(p.get("cache_gb", "2"), 64)
	limit := int64(gb * (1 << 30))
	p.mu.Lock()
	cache := p.cache
	p.mu.Unlock()
	type f struct {
		path string
		size int64
		at   time.Time
	}
	var files []f
	var total int64
	for _, dir := range []string{filepath.Join(cache, "temporary"), cache} {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			info, err := e.Info()
			if err != nil || e.IsDir() {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if dir != cache && time.Since(info.ModTime()) > 6*time.Hour {
				_ = os.Remove(path)
				continue
			}
			files = append(files, f{path, info.Size(), info.ModTime()})
			total += info.Size()
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at.Before(files[j].at) })
	for _, x := range files {
		if total <= limit {
			break
		}
		_ = os.Remove(x.path)
		total -= x.size
	}
}

func (p *plugin) cacheWords() string {
	p.mu.Lock()
	cache := p.cache
	p.mu.Unlock()
	var n int
	var total int64
	dir := cache
	if p.get("mode", "stream") == "download" {
		if f := p.get("folder", ""); f != "" {
			dir = f
		}
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if info, err := e.Info(); err == nil && !e.IsDir() && strings.Contains(e.Name(), " [") {
			n++
			total += info.Size()
		}
	}
	if p.get("mode", "stream") == "stream" {
		return "streaming (YouTube songs fetched just before they play)"
	}
	return fmt.Sprintf("%d songs kept in %s (%.1f GB)", n, dir, float64(total)/(1<<30))
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimPrefix(s, "ERROR: ")
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
