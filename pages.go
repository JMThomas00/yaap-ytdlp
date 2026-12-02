// The library browser's pages, one set per source (each its own tab): a sidebar (where to go, recent searches),
// a start page, the search in sections, and what opens from it. YouTube Music's come from its own API (ytm.go);
// YouTube's and SoundCloud's from yt-dlp.
//
// Paths say their source ("music/album/…", "youtube/channel/…", "soundcloud/user/…"), since the station also asks
// for them without one (a whole album queued, the DJ's chat). "home", "library" and "search" come with the tab's.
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JMThomas00/yaap/sdk"
)

var sourceNames = map[string]string{"music": "YouTube Music", "youtube": "YouTube", "soundcloud": "SoundCloud"}

func (p *plugin) browse(ctx context.Context, r sdk.BrowseRequest) (sdk.Page, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	src, rest := r.Source, strings.Trim(r.Path, "/")
	if s, after, _ := strings.Cut(rest, "/"); sourceNames[s] != "" {
		src, rest = s, after
	} else if sourceNames[rest] != "" {
		src, rest = rest, "home"
	}
	if sourceNames[src] == "" {
		src = "music"
	}
	if rest == "" {
		rest = "home"
	}
	kind, arg, _ := strings.Cut(rest, "/")
	switch kind {
	case "library":
		return p.sidebar(src), nil
	case "home":
		return p.home(ctx, src)
	case "search", "q":
		q := strings.TrimSpace(r.Query)
		if kind == "q" {
			q, _ = url.PathUnescape(arg)
		}
		if q == "" {
			return sdk.Page{Title: "Search " + sourceNames[src]}, nil
		}
		pg, err := p.searchPage(ctx, src, q)
		if err == nil {
			p.remember(src, q)
		}
		return pg, err
	}
	if r.Page > 0 && !pagedKinds[src+"/"+kind] {
		return sdk.Page{}, nil
	}
	switch src + "/" + kind {
	case "music/album":
		return p.ytmAlbum(ctx, arg)
	case "music/artist":
		return p.ytmArtist(ctx, arg, r.Page)
	case "music/playlist":
		return p.ytmPlaylist(ctx, arg, r.Page)
	case "music/new":
		return p.ytmBrowseShelves(ctx, "FEmusic_new_releases_albums", "New releases", nil)
	case "music/charts":
		return p.ytmBrowseShelves(ctx, "FEmusic_charts", "Charts",
			map[string]string{"Top songs": "songs", "Video charts": "videos", "Top albums": "albums", "Top artists": "artists", "Trending": "trending"})
	case "youtube/playlist":
		return p.ytPlaylist(ctx, "youtube", "https://www.youtube.com/playlist?list="+arg, r.Page)
	case "youtube/channel":
		return p.ytChannel(ctx, arg, r.Page)
	case "soundcloud/user":
		return p.scUser(ctx, arg, r.Page)
	case "soundcloud/set":
		return p.scSet(ctx, arg)
	}
	return sdk.Page{}, fmt.Errorf("no page %q", r.Path)
}

// pagedKinds are the pages with a second page (a long playlist, an artist's whole discography).
var pagedKinds = map[string]bool{"music/artist": true, "music/playlist": true, "youtube/playlist": true,
	"youtube/channel": true, "soundcloud/user": true}

// sidebar is the tab's library: where to go, and the searches made lately.
func (p *plugin) sidebar(src string) sdk.Page {
	places := []sdk.Item{{Kind: "folder", Title: "Home", Open: "home"}}
	if src == "music" {
		places = append(places, sdk.Item{Kind: "folder", Title: "New releases", Open: "music/new"},
			sdk.Item{Kind: "folder", Title: "Charts", Open: "music/charts"})
	}
	pg := sdk.Page{Title: sourceNames[src], Sections: []sdk.Section{{ID: "library", Title: sourceNames[src], Items: places}}}
	if rec := p.recent(src); len(rec) > 0 {
		var items []sdk.Item
		for _, q := range rec {
			items = append(items, sdk.Item{Kind: "folder", Title: q, Open: src + "/q/" + url.PathEscape(q)})
		}
		pg.Sections = append(pg.Sections, sdk.Section{ID: "recent", Title: "Recent searches", Items: items})
	}
	return pg
}

// home is a tab's start: YouTube Music's new albums, trending songs and top artists. YouTube and SoundCloud have
// no start page without signing in, so theirs is the latest search again (back where you were).
func (p *plugin) home(ctx context.Context, src string) (sdk.Page, error) {
	if src == "music" {
		var explore, charts sdk.Page
		var e1, e2 error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			explore, e1 = p.ytmBrowseShelves(ctx, "FEmusic_explore", "YouTube Music",
				map[string]string{"New albums & singles": "albums", "Trending": "trending"})
		}()
		go func() {
			defer wg.Done()
			charts, e2 = p.ytmBrowseShelves(ctx, "FEmusic_charts", "", map[string]string{"Top artists": "artists"})
		}()
		wg.Wait()
		if e1 != nil && e2 != nil {
			return sdk.Page{}, e1
		}
		explore.Title, explore.Subtitle = "YouTube Music", "new and trending · 3 or / searches"
		explore.Sections = append(explore.Sections, charts.Sections...)
		return explore, nil
	}
	if rec := p.recent(src); len(rec) > 0 {
		if pg, err := p.searchPage(ctx, src, rec[0]); err == nil && len(pg.Sections) > 0 {
			pg.Title, pg.Subtitle = sourceNames[src], "your last search: "+rec[0]+" · 3 or / searches"
			return pg, nil
		}
	}
	return sdk.Page{Title: sourceNames[src], Subtitle: "3 or / searches " + sourceNames[src]}, nil
}

// ---------- the search ----------

// searchPage is a search in its sections; the same search again within ten minutes is the one already made (the
// browser's refresh of a start page, going back and forth).
func (p *plugin) searchPage(ctx context.Context, src, q string) (sdk.Page, error) {
	key := src + "|" + strings.ToLower(q)
	p.mu.Lock()
	if c, ok := p.searches[key]; ok && time.Since(c.at) < 10*time.Minute {
		p.mu.Unlock()
		return c.page, nil
	}
	p.mu.Unlock()
	pg, err := p.searchFresh(ctx, src, q)
	if err == nil {
		p.mu.Lock()
		if p.searches == nil || len(p.searches) > 50 {
			p.searches = map[string]cachedPage{}
		}
		p.searches[key] = cachedPage{time.Now(), pg}
		p.mu.Unlock()
	}
	return pg, err
}

type cachedPage struct {
	at   time.Time
	page sdk.Page
}

func (p *plugin) searchFresh(ctx context.Context, src, q string) (sdk.Page, error) {
	switch src {
	case "music":
		pg, err := p.ytmSearchPage(ctx, q)
		if err == nil {
			return pg, nil
		}
		items, err2 := p.search(ctx, sdk.SearchRequest{Source: "music", Query: q, Limit: 20}) // yt-dlp, slower
		if err2 != nil {
			return sdk.Page{}, err
		}
		return sdk.Page{Title: "Search", Subtitle: q, Sections: []sdk.Section{{ID: "songs", Title: "Songs", Items: items}}}, nil
	case "youtube":
		return p.ytSearchPage(ctx, q)
	case "soundcloud":
		return p.scSearchPage(ctx, q)
	}
	return sdk.Page{}, errors.New("no such source")
}

// ytSearchPage is YouTube's search: videos, playlists and channels, all asked at once.
func (p *plugin) ytSearchPage(ctx context.Context, q string) (sdk.Page, error) {
	esc := url.QueryEscape(q)
	parts := []struct{ id, title, target string }{
		{"songs", "Videos", "ytsearch20:" + q},
		{"playlists", "Playlists", "https://www.youtube.com/results?search_query=" + esc + "&sp=EgIQAw%3D%3D"},
		{"artists", "Channels", "https://www.youtube.com/results?search_query=" + esc + "&sp=EgIQAg%3D%3D"},
	}
	lists := make([]flat, len(parts))
	errs := make([]error, len(parts))
	var wg sync.WaitGroup
	for i, pt := range parts {
		wg.Add(1)
		go func(i int, target string) {
			defer wg.Done()
			lists[i], errs[i] = flatList(ctx, target, 0, 20)
		}(i, pt.target)
	}
	wg.Wait()
	pg := sdk.Page{Title: "Search", Subtitle: q}
	for i, pt := range parts {
		items := entriesToItems(lists[i].Entries, "youtube")
		if pt.id == "songs" {
			items = p.shortEnough(items)
		}
		if len(items) > 0 {
			pg.Sections = append(pg.Sections, sdk.Section{ID: pt.id, Title: pt.title, Items: items})
		}
	}
	if len(pg.Sections) == 0 && errs[0] != nil {
		return pg, errs[0]
	}
	return pg, nil
}

// scSearchPage is SoundCloud's search: tracks, and the artists who made them.
func (p *plugin) scSearchPage(ctx context.Context, q string) (sdk.Page, error) {
	l, err := flatList(ctx, "scsearch20:"+q, 0, 20)
	if err != nil {
		return sdk.Page{}, err
	}
	pg := sdk.Page{Title: "Search", Subtitle: q}
	tracks := p.shortEnough(entriesToItems(l.Entries, "soundcloud"))
	if len(tracks) > 0 {
		pg.Sections = append(pg.Sections, sdk.Section{ID: "songs", Title: "Tracks", Items: tracks})
	}
	var artists []sdk.Item
	seen := map[string]bool{}
	for _, e := range l.Entries {
		u, err := url.Parse(e.UploaderURL)
		if err != nil || e.Uploader == "" {
			continue
		}
		name := strings.Trim(u.Path, "/")
		if name == "" || strings.Contains(name, "/") || seen[name] {
			continue
		}
		seen[name] = true
		artists = append(artists, sdk.Item{ID: e.UploaderURL, Kind: "artist", Title: e.Uploader, Open: "soundcloud/user/" + name})
	}
	if len(artists) > 0 {
		pg.Sections = append(pg.Sections, sdk.Section{ID: "artists", Title: "Artists", Items: artists})
	}
	return pg, nil
}

// ---------- YouTube and SoundCloud pages ----------

// ytPlaylist is a playlist (YouTube's or YouTube Music's), 100 songs a page.
func (p *plugin) ytPlaylist(ctx context.Context, src, link string, page int) (sdk.Page, error) {
	const per = 100
	l, err := flatList(ctx, link, page*per, per+1)
	if err != nil {
		return sdk.Page{}, err
	}
	items := entriesToItems(l.Entries, src)
	more := len(items) > per
	if more {
		items = items[:per]
	}
	return sdk.Page{Title: l.Title, Subtitle: strings.Join(nonEmpty([]string{l.Uploader, plural(l.Count, "video")}), " · "), Art: l.art(),
		Sections: []sdk.Section{{ID: "songs", Title: "Videos", Items: p.shortEnough(items), More: more, Total: l.Count}}}, nil
}

// ytChannel is a channel: its videos (newest first, 30 a page) and its playlists.
func (p *plugin) ytChannel(ctx context.Context, id string, page int) (sdk.Page, error) {
	const per = 30
	base := "https://www.youtube.com/channel/" + id
	if strings.HasPrefix(id, "@") {
		base = "https://www.youtube.com/" + id
	}
	var vids, lists flat
	var e1, e2 error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); vids, e1 = flatList(ctx, base+"/videos", page*per, per+1) }()
	if page == 0 {
		wg.Add(1)
		go func() { defer wg.Done(); lists, e2 = flatList(ctx, base+"/playlists", 0, 30) }()
	}
	wg.Wait()
	if e1 != nil && (page > 0 || e2 != nil) {
		return sdk.Page{}, e1
	}
	name := strings.TrimSuffix(strings.TrimSuffix(vids.Title, " - Videos"), " - Playlists")
	if name == "" {
		name = strings.TrimSuffix(lists.Title, " - Playlists")
	}
	items := entriesToItems(vids.Entries, "youtube")
	for i := range items {
		if items[i].Artist == "" || strings.EqualFold(items[i].Artist, name) {
			items[i].Artist = name // a channel's own list leaves its name out
		}
	}
	more := len(items) > per
	if more {
		items = items[:per]
	}
	pg := sdk.Page{Title: name, Subtitle: "YouTube channel", Art: vids.art()}
	if len(items) > 0 || page > 0 {
		pg.Sections = append(pg.Sections, sdk.Section{ID: "songs", Title: "Videos", Items: p.shortEnough(items), More: more})
	}
	if pl := entriesToItems(lists.Entries, "youtube"); len(pl) > 0 {
		for i := range pl {
			pl[i].Artist = name
		}
		pg.Sections = append(pg.Sections, sdk.Section{ID: "playlists", Title: "Playlists", Items: pl})
	}
	return pg, nil
}

// scUser is a SoundCloud artist: their tracks (50 a page) and their sets.
func (p *plugin) scUser(ctx context.Context, name string, page int) (sdk.Page, error) {
	const per = 50
	base := "https://soundcloud.com/" + name
	var tracks, sets flat
	var e1, e2 error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); tracks, e1 = flatList(ctx, base+"/tracks", page*per, per+1) }()
	if page == 0 {
		wg.Add(1)
		go func() { defer wg.Done(); sets, e2 = flatList(ctx, base+"/sets", 0, 50) }()
	}
	wg.Wait()
	if e1 != nil && (page > 0 || e2 != nil) {
		return sdk.Page{}, e1
	}
	title := strings.TrimSuffix(tracks.Title, " (Tracks)")
	if title == "" {
		title = strings.TrimSuffix(sets.Title, " (Sets)")
	}
	items := entriesToItems(tracks.Entries, "soundcloud")
	for i := range items {
		if items[i].Artist == "" {
			items[i].Artist = title
		}
	}
	more := len(items) > per
	if more {
		items = items[:per]
	}
	pg := sdk.Page{Title: title, Subtitle: "SoundCloud"}
	if len(items) > 0 || page > 0 {
		pg.Sections = append(pg.Sections, sdk.Section{ID: "songs", Title: "Tracks", Items: items, More: more})
	}
	if s := entriesToItems(sets.Entries, "soundcloud"); len(s) > 0 {
		for i := range s {
			s[i].Artist = title
		}
		pg.Sections = append(pg.Sections, sdk.Section{ID: "playlists", Title: "Sets", Items: s})
	}
	return pg, nil
}

// scSet is a SoundCloud set (an album or playlist). Its list has no names, so each song is looked up (one yt-dlp
// for the whole set); songs a label locks (DRM) can't be played and are left out.
func (p *plugin) scSet(ctx context.Context, path string) (sdk.Page, error) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "yt-dlp", "-J", "--ignore-errors", "--no-warnings", "--skip-download",
		"https://soundcloud.com/"+path).Output() // errors: the locked songs; what's left is still the set
	var l flat
	if err := json.Unmarshal(out, &l); err != nil || l.Title == "" {
		return sdk.Page{}, errors.New("yt-dlp couldn't read that set")
	}
	var ok []entry
	locked := 0
	for _, e := range l.Entries {
		if e.Title == "" {
			locked++
			continue
		}
		ok = append(ok, e)
	}
	items := p.shortEnough(entriesToItems(ok, "soundcloud"))
	sub := []string{l.Uploader, plural(len(items), "track")}
	if locked > 0 {
		sub = append(sub, fmt.Sprintf("%d locked by the label (left out)", locked))
	}
	pg := sdk.Page{Title: l.Title, Subtitle: strings.Join(nonEmpty(sub), " · "), Art: l.art()}
	pg.Sections = []sdk.Section{{ID: "songs", Title: "Tracks", Items: items}}
	if len(items) == 0 && locked > 0 {
		return pg, errors.New("every track in that set is locked by its label (DRM): SoundCloud won't let it play elsewhere")
	}
	return pg, nil
}

// ---------- yt-dlp lists ----------

// flat is a list yt-dlp reads without looking into each entry: a search, a playlist, a channel's videos.
type flat struct {
	Title      string  `json:"title"`
	Uploader   string  `json:"uploader"`
	Channel    string  `json:"channel"`
	Count      int     `json:"playlist_count"`
	Entries    []entry `json:"entries"`
	Thumbnails []struct {
		URL   string `json:"url"`
		Width int    `json:"width"`
	} `json:"thumbnails"`
}

func (f flat) art() string {
	best, bw := "", -1
	for _, t := range f.Thumbnails {
		if t.Width > bw && t.URL != "" {
			best, bw = t.URL, t.Width
		}
	}
	return best
}

// flatList asks yt-dlp for n entries of a list from start (0 first).
func flatList(ctx context.Context, target string, start, n int) (flat, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "yt-dlp", "--flat-playlist", "-J", "--no-warnings",
		"--playlist-start", strconv.Itoa(start+1), "--playlist-end", strconv.Itoa(start+n), target).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return flat{}, fmt.Errorf("yt-dlp: %s", firstLine(string(ee.Stderr)))
		}
		return flat{}, fmt.Errorf("yt-dlp: %v", err)
	}
	var f flat
	if err := json.Unmarshal(out, &f); err != nil {
		return flat{}, errors.New("yt-dlp gave something unexpected")
	}
	if f.Uploader == "" {
		f.Uploader = f.Channel
	}
	return f, nil
}

// entriesToItems turns yt-dlp's entries into items: songs, and the playlists, channels and sets among them.
func entriesToItems(es []entry, src string) []sdk.Item {
	var out []sdk.Item
	for _, e := range es {
		link := e.WebURL
		if link == "" {
			link = e.URL
		}
		if link == "" {
			continue
		}
		u, _ := url.Parse(link)
		it := sdk.Item{ID: link, Title: e.Title}
		if len(e.Thumbnails) > 0 {
			sort.Slice(e.Thumbnails, func(i, j int) bool { return e.Thumbnails[i].Width > e.Thumbnails[j].Width })
			it.Art = e.Thumbnails[0].URL
		}
		switch {
		case u != nil && u.Query().Get("list") != "" && !strings.Contains(u.Path, "watch"):
			it.Kind, it.Open = "playlist", src+"/playlist/"+u.Query().Get("list")
			if src == "music" {
				it.Open = "music/playlist/" + u.Query().Get("list")
			}
			it.Artist = e.Channel
			if e.Count > 0 {
				it.Note = plural(e.Count, "video")
			}
		case u != nil && (strings.HasPrefix(u.Path, "/channel/") || strings.HasPrefix(u.Path, "/@")):
			id := strings.TrimPrefix(u.Path, "/channel/")
			if strings.HasPrefix(u.Path, "/@") {
				id = strings.TrimPrefix(u.Path, "/")
			}
			it.Kind, it.Open = "artist", "youtube/channel/"+strings.Trim(id, "/")
			if e.ChannelFollowers > 0 {
				it.Note = strings.Replace(views(e.ChannelFollowers), "views", "subscribers", 1)
			}
		case u != nil && strings.Contains(u.Host, "soundcloud.com") && strings.Contains(u.Path, "/sets/"):
			it.Kind, it.Open = "playlist", "soundcloud/set/"+strings.Trim(u.Path, "/")
		default:
			artist, title := split(e)
			it.Kind, it.Title, it.Artist, it.Album, it.Duration = "track", title, artist, e.Album, e.Duration
			if title == "" { // SoundCloud lists without names: the link's last part, readable
				it.Title = strings.ReplaceAll(filepath.Base(u.Path), "-", " ")
			}
			if e.ViewCount > 0 {
				it.Note = views(e.ViewCount)
			}
			if e.live() {
				it.Live, it.Note = true, "live"
			}
		}
		out = append(out, it)
	}
	return out
}

// shortEnough leaves out songs longer than the "Longest song" setting (live streams stay: they have no length).
func (p *plugin) shortEnough(items []sdk.Item) []sdk.Item {
	longest, _ := strconv.Atoi(p.get("longest", "20"))
	if longest <= 0 {
		return items
	}
	out := items[:0:0]
	for _, it := range items {
		if it.Kind == "track" && !it.Live && it.Duration > float64(longest*60) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// ---------- recent searches ----------

func (p *plugin) recentFile() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.data == "" {
		return ""
	}
	return filepath.Join(p.data, "recent.json")
}

func (p *plugin) loadRecent() map[string][]string {
	all := map[string][]string{}
	if f := p.recentFile(); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			_ = json.Unmarshal(b, &all)
		}
	}
	return all
}

func (p *plugin) recent(src string) []string { return p.loadRecent()[src] }

// remember puts a search at the top of the tab's recent ones (twelve kept).
func (p *plugin) remember(src, q string) {
	f := p.recentFile()
	if f == "" {
		return
	}
	p.recentMu.Lock()
	defer p.recentMu.Unlock()
	all := p.loadRecent()
	list := []string{q}
	for _, x := range all[src] {
		if !strings.EqualFold(x, q) && len(list) < 12 {
			list = append(list, x)
		}
	}
	all[src] = list
	if b, err := json.Marshal(all); err == nil {
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		_ = os.WriteFile(f, b, 0o644)
	}
}
