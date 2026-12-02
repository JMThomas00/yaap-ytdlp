// YouTube Music's pages, straight from music.youtube.com's own web API (the one its site and yt-dlp use): a search
// in sections, artists, albums, playlists, new releases and charts, in about half a second each, with no sign-in.
// Songs still play through yt-dlp (resolve); this is only for finding them.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/JMThomas00/yaap/sdk"
)

const ytmVersion = "1.20251110.01.00" // the web client's version; YouTube Music answers older ones for a long time

var ytmHTTP = &http.Client{Timeout: 15 * time.Second}

// ytmBase is where the API is (a test points it at saved answers).
var ytmBase = "https://music.youtube.com"

// ytmCall posts to YouTube Music's API (search, browse) and gives back its JSON.
func ytmCall(ctx context.Context, endpoint string, body map[string]any) (map[string]any, error) {
	body["context"] = map[string]any{"client": map[string]any{"clientName": "WEB_REMIX", "clientVersion": ytmVersion, "hl": "en", "gl": "US"}}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ytmBase+"/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://music.youtube.com")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36")
	resp, err := ytmHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("YouTube Music didn't answer: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("YouTube Music said %s", resp.Status)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, errors.New("YouTube Music sent something unexpected")
	}
	return out, nil
}

// ---------- reading its JSON ----------

// dig follows keys (strings) and indexes (ints) into decoded JSON; nil where the path ends.
func dig(o any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := o.(map[string]any)
			if !ok {
				return nil
			}
			o = m[k]
		case int:
			a, ok := o.([]any)
			if !ok || k >= len(a) {
				return nil
			}
			o = a[k]
		}
	}
	return o
}

func str(o any, path ...any) string {
	s, _ := dig(o, path...).(string)
	return s
}

// find collects every value under the key, anywhere below o, in document order.
func find(o any, key string) []any {
	var out []any
	var walk func(any)
	walk = func(o any) {
		switch v := o.(type) {
		case map[string]any:
			for k, x := range v {
				if k == key {
					out = append(out, x)
				}
			}
			for k, x := range v { // depth after the matches at this level, so the order is the page's
				if k != key {
					walk(x)
				}
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(o)
	return out
}

// run is one piece of a text, with where it leads (an artist, an album).
type run struct {
	text, browse, page, video string
}

func runs(o any) []run {
	var out []run
	a, _ := dig(o, "runs").([]any)
	for _, x := range a {
		r := run{text: str(x, "text"), browse: str(x, "navigationEndpoint", "browseEndpoint", "browseId"),
			page:  str(x, "navigationEndpoint", "browseEndpoint", "browseEndpointContextSupportedConfigs", "browseEndpointContextMusicConfig", "pageType"),
			video: str(x, "navigationEndpoint", "watchEndpoint", "videoId")}
		out = append(out, r)
	}
	return out
}

func text(o any) string {
	var b strings.Builder
	for _, r := range runs(o) {
		b.WriteString(r.text)
	}
	return b.String()
}

// parts splits a subtitle at its " • " into its pieces (each with its runs).
func parts(rs []run) [][]run {
	var out [][]run
	cur := []run{}
	for _, r := range rs {
		if strings.TrimSpace(r.text) == "•" {
			out = append(out, cur)
			cur = []run{}
			continue
		}
		cur = append(cur, r)
	}
	return append(out, cur)
}

func joined(rs []run) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString(r.text)
	}
	return strings.TrimSpace(b.String())
}

var clock = regexp.MustCompile(`^(\d+:)?\d{1,2}:\d\d$`)
var yearRe = regexp.MustCompile(`^\d{4}$`)

// seconds reads "3:35" or "1:02:03".
func seconds(s string) float64 {
	n := 0
	for _, p := range strings.Split(strings.TrimSpace(s), ":") {
		v, err := strconv.Atoi(p)
		if err != nil {
			return 0
		}
		n = n*60 + v
	}
	return float64(n)
}

// picture is the biggest thumbnail under o, made larger where YouTube's address says how big (=w120-h120).
var sizeRe = regexp.MustCompile(`=w\d+-h\d+`)

func picture(o any) string {
	best, bw := "", -1.0
	for _, ts := range find(o, "thumbnails") {
		a, _ := ts.([]any)
		for _, t := range a {
			w, _ := dig(t, "width").(float64)
			if u := str(t, "url"); u != "" && w > bw {
				best, bw = u, w
			}
		}
		if best != "" {
			break // the first thumbnail list is the item's own (later ones are badges, avatars)
		}
	}
	if strings.HasPrefix(best, "//") {
		best = "https:" + best
	}
	return sizeRe.ReplaceAllString(best, "=w544-h544")
}

func watch(id string) string { return "https://music.youtube.com/watch?v=" + id }

// pageType of a renderer's own link (album, artist, playlist).
func pageType(r any) string {
	return str(r, "navigationEndpoint", "browseEndpoint", "browseEndpointContextSupportedConfigs", "browseEndpointContextMusicConfig", "pageType")
}

// ---------- items ----------

// listItem reads one row (musicResponsiveListItemRenderer): a song, an album, an artist or a playlist.
// fallbackArtist/album fill in what an album's own rows leave out.
func listItem(r any, fallbackArtist, fallbackAlbum string) (sdk.Item, bool) {
	var cols [][]run
	fc, _ := dig(r, "flexColumns").([]any)
	for _, c := range fc {
		cols = append(cols, runs(dig(c, "musicResponsiveListItemFlexColumnRenderer", "text")))
	}
	if len(cols) == 0 || joined(cols[0]) == "" {
		return sdk.Item{}, false
	}
	title := joined(cols[0])
	dur := ""
	fx, _ := dig(r, "fixedColumns").([]any)
	for _, c := range fx {
		if t := text(dig(c, "musicResponsiveListItemFixedColumnRenderer", "text")); clock.MatchString(t) {
			dur = t
		}
	}
	video := str(r, "playlistItemData", "videoId")
	if video == "" {
		for _, v := range find(dig(r, "overlay"), "videoId") {
			if s, ok := v.(string); ok {
				video = s
				break
			}
		}
	}
	browse, pt := str(r, "navigationEndpoint", "browseEndpoint", "browseId"), pageType(r)
	var sub [][]run
	if len(cols) > 1 {
		sub = parts(cols[1])
	}
	it := sdk.Item{Title: title, Art: picture(dig(r, "thumbnail"))}
	switch {
	case video != "" && browse == "": // a song (or a video)
		it.ID, it.Kind = watch(video), "track"
		var artists []string
		for _, p := range sub {
			s := joined(p)
			switch {
			case clock.MatchString(s):
				if dur == "" {
					dur = s
				}
			case len(p) > 0 && p[0].page == "MUSIC_PAGE_TYPE_ALBUM":
				it.Album = s
			case len(p) > 0 && (p[0].page == "MUSIC_PAGE_TYPE_ARTIST" || p[0].page == "MUSIC_PAGE_TYPE_USER_CHANNEL"):
				artists = append(artists, s)
			case s == "Song" || s == "Video" || strings.HasSuffix(s, "plays") || strings.HasSuffix(s, "views"):
				if strings.HasSuffix(s, "plays") || strings.HasSuffix(s, "views") {
					it.Note = s
				}
			case len(artists) == 0 && s != "":
				artists = append(artists, s) // an artist without a link ("Various Artists")
			}
		}
		for i := 2; i < len(cols); i++ { // an artist's top songs: plays, then the album, in columns of their own
			s := joined(cols[i])
			switch {
			case strings.HasSuffix(s, "plays") || strings.HasSuffix(s, "views"):
				it.Note = s
			case len(cols[i]) > 0 && cols[i][0].page == "MUSIC_PAGE_TYPE_ALBUM":
				it.Album = s
			}
		}
		it.Artist = strings.Join(artists, ", ")
		if it.Artist == "" {
			it.Artist = fallbackArtist
		}
		if it.Album == "" {
			it.Album = fallbackAlbum
		}
		it.Duration = seconds(dur)
	case pt == "MUSIC_PAGE_TYPE_ALBUM":
		it.ID, it.Kind, it.Open = browse, "album", "music/album/"+browse
		kind := "Album"
		for i, p := range sub {
			s := joined(p)
			switch {
			case i == 0 && (s == "Album" || s == "Single" || s == "EP"):
				kind = s
			case yearRe.MatchString(s):
				it.Year = s
			case it.Artist == "" && s != "":
				it.Artist = s
			}
		}
		it.Note = kind
	case pt == "MUSIC_PAGE_TYPE_ARTIST" || pt == "MUSIC_PAGE_TYPE_USER_CHANNEL":
		it.ID, it.Kind, it.Open = browse, "artist", "music/artist/"+browse
		if len(sub) > 1 {
			it.Note = joined(sub[len(sub)-1])
		}
	case pt == "MUSIC_PAGE_TYPE_PLAYLIST" || strings.HasPrefix(browse, "VL"):
		it.ID, it.Kind, it.Open = browse, "playlist", "music/playlist/"+strings.TrimPrefix(browse, "VL")
		if len(sub) > 0 {
			it.Artist = joined(sub[0])
		}
		if len(sub) > 1 {
			it.Note = joined(sub[len(sub)-1])
		}
	default:
		return sdk.Item{}, false
	}
	return it, true
}

// cardItem reads one card from a row of them (musicTwoRowItemRenderer): an album, a single, an artist, a playlist,
// a video.
func cardItem(r any) (sdk.Item, bool) {
	title := text(dig(r, "title"))
	if title == "" {
		return sdk.Item{}, false
	}
	sub := parts(runs(dig(r, "subtitle")))
	it := sdk.Item{Title: title, Art: picture(dig(r, "thumbnailRenderer"))}
	browse, pt := str(r, "navigationEndpoint", "browseEndpoint", "browseId"), pageType(r)
	video := str(r, "navigationEndpoint", "watchEndpoint", "videoId")
	switch {
	case pt == "MUSIC_PAGE_TYPE_ALBUM":
		it.ID, it.Kind, it.Open, it.Note = browse, "album", "music/album/"+browse, "Album"
		for i, p := range sub {
			s := joined(p)
			switch {
			case i == 0 && (s == "Album" || s == "Single" || s == "EP"):
				it.Note = s
			case yearRe.MatchString(s):
				it.Year = s
			case it.Artist == "" && s != "":
				it.Artist = s
			}
		}
	case pt == "MUSIC_PAGE_TYPE_ARTIST" || pt == "MUSIC_PAGE_TYPE_USER_CHANNEL":
		it.ID, it.Kind, it.Open = browse, "artist", "music/artist/"+browse
		it.Note = joined(runs(dig(r, "subtitle")))
	case pt == "MUSIC_PAGE_TYPE_PLAYLIST" || strings.HasPrefix(browse, "VL"):
		it.ID, it.Kind, it.Open = browse, "playlist", "music/playlist/"+strings.TrimPrefix(browse, "VL")
		if len(sub) > 1 {
			it.Artist = joined(sub[1])
		}
	case video != "":
		it.ID, it.Kind = watch(video), "track"
		for _, p := range sub {
			s := joined(p)
			switch {
			case strings.HasSuffix(s, "views") || strings.HasSuffix(s, "plays"):
				it.Note = s
			case it.Artist == "" && s != "" && s != "Song" && s != "Video":
				it.Artist = s
			}
		}
	default:
		return sdk.Item{}, false
	}
	return it, true
}

// shelfItems reads every row and card under o.
func shelfItems(o any, fallbackArtist, fallbackAlbum string) []sdk.Item {
	var out []sdk.Item
	seen := map[string]bool{}
	add := func(it sdk.Item, ok bool) {
		if ok && it.ID != "" && !seen[it.ID] {
			seen[it.ID] = true
			out = append(out, it)
		}
	}
	for _, r := range find(o, "musicResponsiveListItemRenderer") {
		add(listItem(r, fallbackArtist, fallbackAlbum))
	}
	for _, r := range find(o, "musicTwoRowItemRenderer") {
		add(cardItem(r))
	}
	return out
}

// ---------- pages ----------

// The search filters YouTube Music's own tabs use (Songs, Albums, Artists, Community playlists).
var ytmFilters = []struct{ id, title, params string }{
	{"songs", "Songs", "EgWKAQIIAWoKEAkQBRAKEAMQBA%3D%3D"},
	{"artists", "Artists", "EgWKAQIgAWoKEAkQBRAKEAMQBA%3D%3D"},
	{"albums", "Albums", "EgWKAQIYAWoKEAkQBRAKEAMQBA%3D%3D"},
	{"playlists", "Playlists", "EgeKAQQoAEABagoQAxAEEAoQCRAF"},
}

// ytmSearch is one filtered search (songs, albums…).
func ytmSearch(ctx context.Context, q, params string) ([]sdk.Item, error) {
	d, err := ytmCall(ctx, "search", map[string]any{"query": q, "params": params})
	if err != nil {
		return nil, err
	}
	return shelfItems(dig(d, "contents"), "", ""), nil
}

// ytmSearchPage is the search in its sections, all asked at once.
func (p *plugin) ytmSearchPage(ctx context.Context, q string) (sdk.Page, error) {
	type res struct {
		items []sdk.Item
		err   error
	}
	out := make([]res, len(ytmFilters))
	done := make(chan struct{}, len(ytmFilters))
	for i, f := range ytmFilters {
		go func(i int, params string) {
			out[i].items, out[i].err = ytmSearch(ctx, q, params)
			done <- struct{}{}
		}(i, f.params)
	}
	for range ytmFilters {
		<-done
	}
	pg := sdk.Page{Title: "Search", Subtitle: q}
	var firstErr error
	for i, f := range ytmFilters {
		if out[i].err != nil {
			firstErr = out[i].err
			continue
		}
		items := out[i].items
		if f.id == "songs" {
			items = p.shortEnough(items)
		}
		if len(items) > 0 {
			pg.Sections = append(pg.Sections, sdk.Section{ID: f.id, Title: f.title, Items: items})
		}
	}
	if len(pg.Sections) == 0 && firstErr != nil {
		return pg, firstErr
	}
	return pg, nil
}

// ytmAlbum is an album's songs.
func (p *plugin) ytmAlbum(ctx context.Context, id string) (sdk.Page, error) {
	d, err := ytmCall(ctx, "browse", map[string]any{"browseId": id})
	if err != nil {
		return sdk.Page{}, err
	}
	var h any
	if hs := find(d, "musicResponsiveHeaderRenderer"); len(hs) > 0 {
		h = hs[0]
	}
	title, artist := text(dig(h, "title")), text(dig(h, "straplineTextOne"))
	year, kind := "", "Album"
	for i, p := range parts(runs(dig(h, "subtitle"))) {
		s := joined(p)
		if i == 0 && s != "" {
			kind = s
		}
		if yearRe.MatchString(s) {
			year = s
		}
	}
	songs := shelfItems(find(d, "musicShelfRenderer"), artist, title)
	for i := range songs {
		songs[i].Year = year
		songs[i].Art = "" // the album's picture is the page's
	}
	sub := []string{artist, kind}
	if year != "" {
		sub = append(sub, year)
	}
	if more := strings.ReplaceAll(text(dig(h, "secondSubtitle")), " • ", " · "); more != "" {
		sub = append(sub, more)
	}
	return sdk.Page{Title: title, Subtitle: strings.Join(nonEmpty(sub), " · "), Art: picture(dig(h, "thumbnail")),
		Sections: []sdk.Section{{ID: "songs", Title: "Songs", Items: songs}}}, nil
}

func nonEmpty(a []string) []string {
	var out []string
	for _, s := range a {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// artistPage is what an artist's page holds, kept a little while (its second page needs the first's links).
type artistPage struct {
	at       time.Time
	page     sdk.Page
	allSongs string               // the playlist of all their songs
	more     map[string][2]string // section → the browse id and params of its full list
	seen     map[string]bool
}

// ytmArtist is an artist: Popular, Albums, Singles & EPs, Fans might also like. Page 1: the rest of Popular and of
// the albums and singles.
func (p *plugin) ytmArtist(ctx context.Context, id string, page int) (sdk.Page, error) {
	a, err := p.artistFirst(ctx, id)
	if err != nil {
		return sdk.Page{}, err
	}
	if page == 0 {
		return a.page, nil
	}
	if page > 1 {
		return sdk.Page{Title: a.page.Title}, nil
	}
	out := sdk.Page{Title: a.page.Title}
	if a.allSongs != "" {
		if more, err := p.ytmPlaylistSongs(ctx, a.allSongs); err == nil {
			var add []sdk.Item
			for _, it := range more {
				if !a.seen[it.ID] {
					add = append(add, it)
				}
			}
			out.Sections = append(out.Sections, sdk.Section{ID: "songs", Title: "Popular", Items: add})
		}
	}
	for _, sid := range []string{"albums", "singles"} {
		m, ok := a.more[sid]
		if !ok {
			continue
		}
		d, err := ytmCall(ctx, "browse", map[string]any{"browseId": m[0], "params": m[1]})
		if err != nil {
			continue
		}
		var add []sdk.Item
		for _, it := range shelfItems(dig(d, "contents"), a.page.Title, "") {
			if !a.seen[it.ID] && it.Kind == "album" {
				if it.Artist == "" {
					it.Artist = a.page.Title
				}
				if sid == "singles" && it.Note == "Album" {
					it.Note = "Single"
				}
				add = append(add, it)
			}
		}
		out.Sections = append(out.Sections, sdk.Section{ID: sid, Items: add})
	}
	return out, nil
}

func (p *plugin) artistFirst(ctx context.Context, id string) (*artistPage, error) {
	p.mu.Lock()
	if a, ok := p.artists[id]; ok && time.Since(a.at) < 10*time.Minute {
		p.mu.Unlock()
		return a, nil
	}
	p.mu.Unlock()
	d, err := ytmCall(ctx, "browse", map[string]any{"browseId": id})
	if err != nil {
		return nil, err
	}
	var h any
	for _, k := range []string{"musicImmersiveHeaderRenderer", "musicVisualHeaderRenderer", "musicResponsiveHeaderRenderer"} {
		if hs := find(d, k); len(hs) > 0 {
			h = hs[0]
			break
		}
	}
	name := text(dig(h, "title"))
	a := &artistPage{at: time.Now(), more: map[string][2]string{}, seen: map[string]bool{}}
	a.page = sdk.Page{Title: name, Art: picture(dig(h, "thumbnail")), Subtitle: text(dig(h, "monthlyListenerCount"))}
	if a.page.Subtitle == "" {
		a.page.Subtitle = text(dig(h, "subscriptionButton", "subscribeButtonRenderer", "subscriberCountText"))
	}
	for _, sh := range find(d, "musicShelfRenderer") { // Top songs
		songs := shelfItems(dig(sh, "contents"), name, "")
		for _, it := range songs {
			a.seen[it.ID] = true
		}
		sec := sdk.Section{ID: "songs", Title: "Popular", Items: p.shortEnough(songs)}
		if b := str(sh, "bottomEndpoint", "browseEndpoint", "browseId"); b != "" {
			a.allSongs, sec.More = strings.TrimPrefix(b, "VL"), true
		}
		if len(sec.Items) > 0 {
			a.page.Sections = append(a.page.Sections, sec)
		}
		break
	}
	for _, car := range find(d, "musicCarouselShelfRenderer") {
		hd := dig(car, "header", "musicCarouselShelfBasicHeaderRenderer")
		title := text(dig(hd, "title"))
		// Albums, singles and who else to try: what fits beside Popular (videos and playlists are the YouTube tab's)
		sid := map[string]string{"Albums": "albums", "Singles & EPs": "singles", "Singles": "singles",
			"Fans might also like": "related"}[title]
		if sid == "" {
			continue
		}
		items := shelfItems(dig(car, "contents"), name, "")
		for i := range items {
			a.seen[items[i].ID] = true
			if items[i].Kind == "album" && items[i].Artist == "" {
				items[i].Artist = name
			}
			if sid == "singles" && items[i].Note == "Album" {
				items[i].Note = "Single"
			}
		}
		sec := sdk.Section{ID: sid, Title: title, Items: items}
		be := dig(hd, "moreContentButton", "buttonRenderer", "navigationEndpoint", "browseEndpoint")
		if b := str(be, "browseId"); b != "" && (sid == "albums" || sid == "singles") {
			a.more[sid] = [2]string{b, str(be, "params")}
			sec.More = true
		}
		if len(items) > 0 {
			a.page.Sections = append(a.page.Sections, sec)
		}
	}
	if name == "" && len(a.page.Sections) == 0 {
		return nil, errors.New("YouTube Music has no page for that artist")
	}
	p.mu.Lock()
	if p.artists == nil {
		p.artists = map[string]*artistPage{}
	}
	p.artists[id] = a
	p.mu.Unlock()
	return a, nil
}

// ytmPlaylistSongs is every song on a YouTube Music playlist (yt-dlp reads all of it, past the first hundred).
func (p *plugin) ytmPlaylistSongs(ctx context.Context, list string) ([]sdk.Item, error) {
	pl, err := flatList(ctx, "https://music.youtube.com/playlist?list="+list, 0, 500)
	if err != nil {
		return nil, err
	}
	return p.shortEnough(entriesToItems(pl.Entries, "music")), nil
}

// ytmPlaylist is a playlist's page: its name and its songs (a long one in pages of 100).
func (p *plugin) ytmPlaylist(ctx context.Context, list string, page int) (sdk.Page, error) {
	const per = 100
	pl, err := flatList(ctx, "https://music.youtube.com/playlist?list="+list, page*per, per+1)
	if err != nil {
		return sdk.Page{}, err
	}
	items := entriesToItems(pl.Entries, "music")
	more := len(items) > per
	if more {
		items = items[:per]
	}
	sub := nonEmpty([]string{pl.Uploader, plural(pl.Count, "song")})
	return sdk.Page{Title: strings.TrimPrefix(pl.Title, "Album - "), Subtitle: strings.Join(sub, " · "), Art: pl.art(),
		Sections: []sdk.Section{{ID: "songs", Title: "Songs", Items: p.shortEnough(items), More: more, Total: pl.Count}}}, nil
}

// ytmBrowseShelves is a YouTube Music page made of rows of cards (Explore, New releases, Charts), the rows kept.
func (p *plugin) ytmBrowseShelves(ctx context.Context, browseID, title string, keep map[string]string) (sdk.Page, error) {
	d, err := ytmCall(ctx, "browse", map[string]any{"browseId": browseID})
	if err != nil {
		return sdk.Page{}, err
	}
	pg := sdk.Page{Title: title}
	for _, car := range find(d, "musicCarouselShelfRenderer") {
		t := text(dig(car, "header", "musicCarouselShelfBasicHeaderRenderer", "title"))
		sid, ok := keep[t]
		if !ok {
			continue
		}
		items := shelfItems(dig(car, "contents"), "", "")
		if sid == "trending" || sid == "videos" {
			items = p.shortEnough(items)
		}
		if len(items) > 0 {
			pg.Sections = append(pg.Sections, sdk.Section{ID: sid, Title: t, Items: items})
		}
	}
	for _, g := range find(d, "gridRenderer") { // New releases: one grid
		items := shelfItems(g, "", "")
		if len(items) > 0 {
			pg.Sections = append(pg.Sections, sdk.Section{ID: "albums", Title: "New albums & singles", Items: items})
		}
	}
	if len(pg.Sections) == 0 {
		return pg, errors.New("YouTube Music sent an empty page")
	}
	return pg, nil
}

func plural(n int, w string) string {
	if n <= 0 {
		return ""
	}
	if n == 1 {
		return "1 " + w
	}
	return fmt.Sprintf("%d %ss", n, w)
}
