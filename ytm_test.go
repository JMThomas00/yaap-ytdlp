package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/JMThomas00/yaap/sdk"
)

// savedYTM answers like YouTube Music, from answers saved in testdata (2026-12-01): a search for "deftones" in each
// of its tabs, the album Around the Fur and Deftones' artist page.
func savedYTM(t *testing.T) {
	t.Helper()
	files := map[string]string{}
	for _, f := range ytmFilters {
		files[f.params] = "testdata/ytm-search-" + f.id + ".json.gz"
	}
	files["MPREb_ldHH2TnjL9l"] = "testdata/ytm-album.json.gz"
	files["UCXQtyZ6gWbOYR5B8Sc2sr3g"] = "testdata/ytm-artist.json.gz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Params, BrowseID string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		name := files[body.Params]
		if strings.HasSuffix(r.URL.Path, "/browse") {
			name = files[body.BrowseID]
		}
		f, err := os.Open(name)
		if err != nil {
			http.Error(w, "no saved answer", 404)
			return
		}
		defer f.Close()
		z, _ := gzip.NewReader(f)
		io.Copy(w, z)
	}))
	old := ytmBase
	ytmBase = srv.URL
	t.Cleanup(func() { ytmBase = old; srv.Close() })
}

func newTestPlugin(t *testing.T) *plugin {
	return &plugin{settings: map[string]string{}, busy: map[string]*sync.Mutex{}, data: t.TempDir()}
}

func section(pg sdk.Page, id string) *sdk.Section {
	for i := range pg.Sections {
		if pg.Sections[i].ID == id {
			return &pg.Sections[i]
		}
	}
	return nil
}

func TestYTMSearchPage(t *testing.T) {
	savedYTM(t)
	p := newTestPlugin(t)
	pg, err := p.browse(context.Background(), sdk.BrowseRequest{Source: "music", Path: "search", Query: "deftones"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range pg.Sections {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "songs,artists,albums,playlists" {
		t.Fatalf("sections: %v", ids)
	}
	song := section(pg, "songs").Items[0]
	if song.Kind != "track" || !strings.HasPrefix(song.ID, "https://music.youtube.com/watch?v=") || song.Title == "" ||
		song.Artist != "Deftones" || song.Album == "" || song.Duration < 60 || song.Art == "" {
		t.Errorf("a song has its link, name, artist, album, length and picture: %+v", song)
	}
	ar := section(pg, "artists").Items[0]
	if ar.Kind != "artist" || ar.Title != "Deftones" || ar.Open != "music/artist/UCXQtyZ6gWbOYR5B8Sc2sr3g" {
		t.Errorf("the artist opens their page: %+v", ar)
	}
	al := section(pg, "albums").Items[0]
	if al.Kind != "album" || al.Artist != "Deftones" || len(al.Year) != 4 || !strings.HasPrefix(al.Open, "music/album/MPREb_") {
		t.Errorf("an album has its artist and year and opens: %+v", al)
	}
	pl := section(pg, "playlists").Items[0]
	if pl.Kind != "playlist" || !strings.HasPrefix(pl.Open, "music/playlist/") || strings.HasPrefix(pl.Open, "music/playlist/VL") {
		t.Errorf("a playlist opens by its list id: %+v", pl)
	}
	// the search is remembered for the sidebar, newest first
	side, _ := p.browse(context.Background(), sdk.BrowseRequest{Source: "music", Path: "library"})
	if r := section(side, "recent"); r == nil || r.Items[0].Title != "deftones" || r.Items[0].Open != "music/q/deftones" {
		t.Errorf("recent searches: %+v", side.Sections)
	}
}

func TestYTMAlbumAndArtist(t *testing.T) {
	savedYTM(t)
	p := newTestPlugin(t)
	al, err := p.browse(context.Background(), sdk.BrowseRequest{Path: "music/album/MPREb_ldHH2TnjL9l"})
	if err != nil {
		t.Fatal(err)
	}
	songs := section(al, "songs")
	if al.Title != "Around the Fur" || !strings.HasPrefix(al.Subtitle, "Deftones · Album · 1997") || al.Art == "" ||
		songs == nil || len(songs.Items) != 10 {
		t.Fatalf("the album: %q %q, %v", al.Title, al.Subtitle, al.Sections)
	}
	for _, s := range songs.Items {
		if s.Artist != "Deftones" || s.Album != "Around the Fur" || s.Year != "1997" || s.Duration < 60 || s.Kind != "track" {
			t.Errorf("an album's song carries the album's artist, name and year: %+v", s)
		}
	}
	ar, err := p.browse(context.Background(), sdk.BrowseRequest{Path: "music/artist/UCXQtyZ6gWbOYR5B8Sc2sr3g"})
	if err != nil {
		t.Fatal(err)
	}
	pop := section(ar, "songs")
	if ar.Title != "Deftones" || pop == nil || pop.Title != "Popular" || len(pop.Items) == 0 || !pop.More {
		t.Fatalf("the artist's Popular songs (key 6), with more to come: %q %+v", ar.Title, ar.Sections)
	}
	albums, singles, related := section(ar, "albums"), section(ar, "singles"), section(ar, "related")
	if v := section(ar, "videos"); v != nil {
		t.Errorf("videos are the YouTube tab's: %+v", v)
	}
	if albums == nil || len(albums.Items) == 0 || albums.Items[0].Note != "Album" || albums.Items[0].Artist != "Deftones" {
		t.Errorf("albums: %+v", albums)
	}
	if singles == nil || len(singles.Items) == 0 || singles.Items[0].Note != "Single" {
		t.Errorf("singles say so (a whole artist queued leaves them out): %+v", singles)
	}
	if related == nil || related.Items[0].Kind != "artist" {
		t.Errorf("fans might also like: %+v", related)
	}
}

func TestPathsSayTheirSource(t *testing.T) {
	p := newTestPlugin(t)
	for _, tc := range []struct{ src, path, title string }{
		{"youtube", "library", "YouTube"}, {"soundcloud", "library", "SoundCloud"}, {"", "library", "YouTube Music"},
		{"", "youtube/library", "YouTube"}, {"music", "soundcloud/library", "SoundCloud"},
	} {
		pg, err := p.browse(context.Background(), sdk.BrowseRequest{Source: tc.src, Path: tc.path})
		if err != nil || pg.Title != tc.title {
			t.Errorf("%q %q: %q %v", tc.src, tc.path, pg.Title, err)
		}
	}
}

func TestShortEnough(t *testing.T) {
	p := newTestPlugin(t)
	p.settings["longest"] = "10"
	in := []sdk.Item{{Kind: "track", Duration: 300}, {Kind: "track", Duration: 900}, {Kind: "track", Live: true}, {Kind: "album"}}
	if out := p.shortEnough(in); len(out) != 3 || out[0].Duration != 300 {
		t.Errorf("over ten minutes left out, live and albums kept: %+v", out)
	}
	if len(in) != 4 {
		t.Error("the list given is left as it was")
	}
}

func TestSplitArtistAndTitle(t *testing.T) {
	for _, tc := range []struct{ in, artist, title string }{
		{"Deftones –  Risk (Official Visualizer)", "Deftones", "Risk"},
		{"Deftones - Sextape [Official Music Video]", "Deftones", "Sextape"},
		{"Cherry waves", "Deftones", "Cherry waves"},
	} {
		a, ti := split(entry{Title: tc.in, Channel: "Deftones"})
		if a != tc.artist || ti != tc.title {
			t.Errorf("%q: %q / %q", tc.in, a, ti)
		}
	}
}
