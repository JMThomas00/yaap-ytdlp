// yaap-ytdlp: a YAAP Radio source plugin. Searches YouTube Music, YouTube or SoundCloud with yt-dlp; a song the
// station wants to play is downloaded once (best audio, its title and artist written into the file) into the
// plugin's cache and handed to the station as a file, so it plays like a song from the shelf.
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
	busy     map[string]*sync.Mutex // one download per song at a time
}

func main() {
	p := &plugin{settings: map[string]string{}, busy: map[string]*sync.Mutex{}}
	sdk.Serve(sdk.Plugin{
		Hello: func(ctx context.Context, h sdk.Hello) (sdk.Welcome, error) {
			p.mu.Lock()
			p.settings, p.cache = h.Settings, h.CacheDir
			p.mu.Unlock()
			v, err := exec.CommandContext(ctx, "yt-dlp", "--version").Output()
			if err != nil {
				return sdk.Welcome{}, errors.New("yt-dlp isn't installed (it's in most package managers: yt-dlp)")
			}
			sdk.Status("yt-dlp " + strings.TrimSpace(string(v)) + " · " + p.cacheWords())
			return sdk.Welcome{Protocol: sdk.Protocol, Provides: []string{"search", "resolve"}, Sources: []sdk.Source{
				{ID: "music", Name: "YouTube Music"}, {ID: "youtube", Name: "YouTube"}, {ID: "soundcloud", Name: "SoundCloud"}}}, nil
		},
		Settings: func(ctx context.Context, s map[string]string) error {
			p.mu.Lock()
			p.settings = s
			p.mu.Unlock()
			return nil
		},
		Search:  p.search,
		Resolve: p.resolve,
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
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	URL        string  `json:"url"`
	WebURL     string  `json:"webpage_url"`
	Duration   float64 `json:"duration"`
	Channel    string  `json:"channel"`
	Uploader   string  `json:"uploader"`
	Artists    []string `json:"artists"`
	Track      string  `json:"track"`
	Album      string  `json:"album"`
	ViewCount  int64   `json:"view_count"`
	Thumbnails []struct {
		URL   string `json:"url"`
		Width int    `json:"width"`
	} `json:"thumbnails"`
	IEKey      string `json:"ie_key"`
	LiveStatus string `json:"live_status"`
}

func (e entry) live() bool { return e.LiveStatus == "is_live" || e.LiveStatus == "is_upcoming" }

func (p *plugin) search(ctx context.Context, q sdk.SearchRequest) ([]sdk.Item, error) {
	limit := max(1, min(q.Limit, 30))
	var target string
	where := q.Source
	if where == "" {
		where = "music"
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

var noise = regexp.MustCompile(`(?i)\s*[\(\[](official( music| lyric)? video|official audio|lyrics?( video)?|audio|hd|hq|4k|visuali[sz]er|music video|remastered( \d{4})?)[\)\]]`)

// split finds the artist and title: the site's own (YouTube Music), "Artist - Title", or the channel.
func split(e entry) (artist, title string) {
	title = strings.TrimSpace(noise.ReplaceAllString(e.Title, ""))
	if e.Track != "" {
		title = e.Track
	}
	if len(e.Artists) > 0 {
		return strings.Join(e.Artists, ", "), title
	}
	if a, t, ok := strings.Cut(title, " - "); ok && e.Track == "" {
		return strings.TrimSpace(a), strings.TrimSpace(t)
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

// ---------- resolve: download once, keep it ----------

var unsafe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func (p *plugin) resolve(ctx context.Context, r sdk.ResolveRequest) (sdk.Playable, error) {
	if !strings.HasPrefix(r.ID, "https://") {
		return sdk.Playable{}, errors.New("not a link this plugin made")
	}
	key := unsafe.ReplaceAllString(strings.TrimPrefix(strings.TrimPrefix(r.ID, "https://"), "www."), "_")
	if len(key) > 120 {
		key = key[len(key)-120:]
	}
	p.mu.Lock()
	lock := p.busy[key]
	if lock == nil {
		lock = &sync.Mutex{}
		p.busy[key] = lock
	}
	cache := p.cache
	p.mu.Unlock()
	lock.Lock()
	defer lock.Unlock()

	if have, _ := filepath.Glob(filepath.Join(cache, key+".*")); len(have) > 0 {
		for _, f := range have {
			if !strings.HasSuffix(f, ".part") && !strings.HasSuffix(f, ".json") {
				now := time.Now()
				_ = os.Chtimes(f, now, now) // kept longest by the cache's tidy-up
				return p.playable(f, key)
			}
		}
	}
	sdk.Status("Downloading…")
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	tmpl := filepath.Join(cache, key+".%(ext)s")
	var out []byte
	var err error
	for try := 0; try < 3; try++ { // YouTube refuses now and then (HTTP 403); a moment later it usually doesn't
		if try > 0 {
			sdk.Status(fmt.Sprintf("Downloading… (try %d)", try+1))
			time.Sleep(time.Duration(try*2) * time.Second)
		}
		out, err = exec.CommandContext(ctx, "yt-dlp", "--no-playlist", "--no-warnings", "--retries", "3",
			"--fragment-retries", "3", "-f", "bestaudio[ext=m4a]/bestaudio/best", "-x", "--audio-quality", "0",
			"--embed-metadata", "--write-info-json", "--match-filter", "!is_live & live_status!=is_upcoming",
			"-o", tmpl, "--print", "after_move:filepath", r.ID).Output()
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	defer p.tidy()
	if err != nil {
		sdk.Status("Download failed")
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return sdk.Playable{}, fmt.Errorf("yt-dlp: %s", firstLine(string(ee.Stderr)))
		}
		return sdk.Playable{}, fmt.Errorf("yt-dlp: %v", err)
	}
	path := strings.TrimSpace(lastLine(string(out)))
	if path == "" { // the filter skipped it: a live stream would record forever
		sdk.Status("Ready · " + p.cacheWords())
		return sdk.Playable{}, errors.New("that's a live stream: those can't play on the station yet")
	}
	if _, err := os.Stat(path); err != nil {
		return sdk.Playable{}, errors.New("yt-dlp didn't say where it put the song")
	}
	pl, err := p.playable(path, key)
	if err == nil && pl.Artist != "" { // the station reads the file's tags: make them the clean names
		retag(path, pl.Artist, pl.Title)
	}
	sdk.Status("Ready · " + p.cacheWords())
	return pl, err
}

// playable is a cached file with what its info file says about it.
func (p *plugin) playable(path, key string) (sdk.Playable, error) {
	pl := sdk.Playable{Path: path}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(path), key+".info.json"))
	if err == nil {
		var e entry
		if json.Unmarshal(b, &e) == nil {
			a, t := split(e)
			pl.Item = sdk.Item{ID: e.WebURL, Kind: "track", Title: t, Artist: a, Album: e.Album, Duration: e.Duration}
		}
	}
	return pl, nil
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

// tidy deletes the least recently played downloads beyond the cache size.
func (p *plugin) tidy() {
	gb, _ := strconv.ParseFloat(p.get("cache_gb", "2"), 64)
	limit := int64(gb * (1 << 30))
	p.mu.Lock()
	cache := p.cache
	p.mu.Unlock()
	ents, _ := os.ReadDir(cache)
	type f struct {
		path string
		size int64
		at   time.Time
	}
	var files []f
	var total int64
	for _, e := range ents {
		info, err := e.Info()
		if err != nil || e.IsDir() || strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		files = append(files, f{filepath.Join(cache, e.Name()), info.Size(), info.ModTime()})
		total += info.Size()
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at.Before(files[j].at) })
	for _, x := range files {
		if total <= limit {
			break
		}
		_ = os.Remove(x.path)
		base := strings.TrimSuffix(x.path, filepath.Ext(x.path))
		_ = os.Remove(base + ".info.json")
		total -= x.size
	}
}

func (p *plugin) cacheWords() string {
	p.mu.Lock()
	cache := p.cache
	p.mu.Unlock()
	ents, _ := os.ReadDir(cache)
	var n int
	var total int64
	for _, e := range ents {
		if info, err := e.Info(); err == nil && !e.IsDir() && !strings.HasSuffix(e.Name(), ".json") {
			n++
			total += info.Size()
		}
	}
	return fmt.Sprintf("%d songs kept (%.1f GB)", n, float64(total)/(1<<30))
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
