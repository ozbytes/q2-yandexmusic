package yandex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func songJSON(id int) string {
	return fmt.Sprintf(`{"id":"%d","title":"Song %d","artists":[{"name":"A"}],"albums":[{"id":100,"title":"Alb","year":2020}],"durationMs":1000}`, id, id)
}

func serve(t *testing.T, routes map[string]string) *Client {
	t.Helper()
	mux := http.NewServeMux()
	for path, body := range routes {
		body := body
		mux.HandleFunc("/api.music.yandex.net"+path, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) })
	}
	return fake(t, "tok", "en", mux)
}

func titles(ts []Track) string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Title)
	}
	return strings.Join(out, ",")
}

func TestTracksByIDChunks(t *testing.T) {
	var sizes []int
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/tracks", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		ids := strings.Split(r.Form.Get("track-ids"), ",")
		sizes = append(sizes, len(ids))
		var out []string
		for range ids {
			out = append(out, songJSON(1))
		}
		fmt.Fprintf(w, `{"result":[%s]}`, strings.Join(out, ","))
	})
	ids := make([]string, 150)
	for i := range ids {
		ids[i] = fmt.Sprint(i)
	}
	ts, err := fake(t, "tok", "en", mux).TracksByID(context.Background(), ids)
	if err != nil || len(ts) != 150 || fmt.Sprint(sizes) != "[100 50]" {
		t.Fatalf("%d tracks, chunks %v, %v", len(ts), sizes, err)
	}
}

// A playlist is read as ids (about 330 bytes a song, against 3 KB with each song's details, which
// for a big playlist passed the reply limit), cut to limit, and its songs fetched in batches.
func TestPlaylistTracks(t *testing.T) {
	var asked string
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/users/5/playlists/9", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("rich-tracks") != "false" {
			t.Errorf("query %v", r.URL.Query())
		}
		w.Write([]byte(`{"result":{"title":"Rock","tracks":[{"id":1,"albumId":100},{"id":2,"albumId":100},{"id":3,"albumId":100}]}}`))
	})
	mux.HandleFunc("/api.music.yandex.net/tracks", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		asked = r.Form.Get("track-ids")
		w.Write([]byte(`{"result":[` + songJSON(1) + `,` + songJSON(2) + `]}`))
	})
	ts, title, err := fake(t, "tok", "en", mux).PlaylistTracks(context.Background(), 5, 9, 2)
	if err != nil || titles(ts) != "Song 1,Song 2" || !ts[0].Available || asked != "1:100,2:100" || title != "Rock" {
		t.Fatalf("%v %q %v asked %q", titles(ts), title, err, asked)
	}
}

func TestAlbumTracksVolumes(t *testing.T) {
	c := serve(t, map[string]string{"/albums/100/with-tracks": `{"result":{"id":100,"volumes":[[` + songJSON(1) + `,` + songJSON(2) + `],[` + songJSON(3) + `]]}}`})
	ts, err := c.AlbumTracks(context.Background(), "100")
	if err != nil || titles(ts) != "Song 1,Song 2,Song 3" {
		t.Fatalf("%v %v", titles(ts), err)
	}
}

func TestUnavailableTrack(t *testing.T) {
	c := serve(t, map[string]string{"/landing3/chart": `{"result":{"chart":{"tracks":[{"track":{"id":"1","title":"X","available":false}},{"track":` + songJSON(2) + `}]}}}`})
	ts, err := c.Chart(context.Background())
	if err != nil || len(ts) != 2 || ts[0].Available || !ts[1].Available {
		t.Fatalf("%+v %v", ts, err)
	}
}

func TestArtist(t *testing.T) {
	c := serve(t, map[string]string{
		"/artists/3/tracks":        `{"result":{"tracks":[` + songJSON(1) + `]}}`,
		"/artists/3/direct-albums": `{"result":{"albums":[{"id":7,"title":"First","year":1999,"trackCount":10,"artists":[{"name":"A"}]}]}}`,
	})
	ts, err := c.ArtistTracks(context.Background(), "3")
	if err != nil || titles(ts) != "Song 1" {
		t.Fatalf("%v %v", ts, err)
	}
	as, err := c.ArtistAlbums(context.Background(), "3")
	if err != nil || len(as) != 1 || as[0] != (Album{ID: "7", Title: "First", Artist: "A", Year: 1999, Count: 10}) {
		t.Fatalf("%+v %v", as, err)
	}
}

func TestPlaylists(t *testing.T) {
	c := serve(t, map[string]string{
		"/users/7/playlists/list":  `{"result":[{"title":"Mine","kind":3,"trackCount":12,"owner":{"uid":7}}]}`,
		"/users/7/likes/playlists": `{"result":[{"playlist":{"title":"Theirs","kind":5,"trackCount":40,"owner":{"uid":9}}}]}`,
	})
	own, liked, err := c.Playlists(context.Background(), 7)
	if err != nil || len(own) != 1 || own[0] != (Playlist{Owner: 7, Kind: 3, Title: "Mine", Count: 12}) ||
		len(liked) != 1 || liked[0] != (Playlist{Owner: 9, Kind: 5, Title: "Theirs", Count: 40}) {
		t.Fatalf("%+v %+v %v", own, liked, err)
	}
}

func TestPersonalPlaylists(t *testing.T) {
	c := serve(t, map[string]string{"/landing3": `{"result":{"blocks":[{"entities":[{"data":{"type":"recentTracks","data":{"title":"Премьера","kind":21,"trackCount":20,"owner":{"uid":692}}}}]}]}}`})
	ps, err := c.PersonalPlaylists(context.Background())
	if err != nil || len(ps) != 1 || ps[0] != (Playlist{Owner: 692, Kind: 21, Title: "Премьера", Count: 20}) {
		t.Fatalf("%+v %v", ps, err)
	}
}

func TestLikedAlbumsMarksBooks(t *testing.T) {
	c := serve(t, map[string]string{"/users/7/likes/albums": `{"result":[` +
		`{"album":{"id":1,"title":"1984","type":"audiobook","metaType":"podcast","trackCount":26,"artists":[{"name":"Orwell"}]}},` +
		`{"album":{"id":2,"title":"Disc","year":2001,"trackCount":11,"artists":[{"name":"Band"}]}}]}`})
	as, err := c.LikedAlbums(context.Background(), 7)
	if err != nil || len(as) != 2 || !as[0].Book || as[1].Book || as[1].Artist != "Band" || as[1].Year != 2001 {
		t.Fatalf("%+v %v", as, err)
	}
}

func TestLikedArtistsBothShapes(t *testing.T) {
	c := serve(t, map[string]string{"/users/7/likes/artists": `{"result":[{"artist":{"id":1,"name":"One"}},{"id":2,"name":"Two"}]}`})
	as, err := c.LikedArtists(context.Background(), 7)
	if err != nil || len(as) != 2 || as[0] != (Artist{ID: "1", Name: "One"}) || as[1] != (Artist{ID: "2", Name: "Two"}) {
		t.Fatalf("%+v %v", as, err)
	}
}

func TestSearch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api.music.yandex.net/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("text") != "рок\t%" || q.Get("type") != "all" || q.Get("page") != "0" {
			t.Errorf("query %v", q)
		}
		w.Write([]byte(`{"result":{"best":{"type":"artist","result":{"id":1,"name":"КИНО"}},` +
			`"tracks":{"total":120,"results":[` + songJSON(1) + `]},` +
			`"artists":{"total":3,"results":[{"id":1,"name":"КИНО"}]},` +
			`"albums":{"total":0,"results":[]}}}`))
	})
	r, err := fake(t, "tok", "en", mux).Search(context.Background(), "рок\t%", "all", 0)
	if err != nil || r.Best != "artist" || len(r.Tracks) != 1 || len(r.Artists) != 1 || r.Totals["track"] != 120 ||
		r.Totals["artist"] != 3 || r.Totals["album"] != 0 || r.Totals["playlist"] != 0 || r.BestArtist.Name != "КИНО" {
		t.Fatalf("%+v %v", r, err)
	}
}

// Each list row's cover address: an album's coverUri; a playlist's cover (a picture, else a mosaic's
// first picture, else ogImage); an artist's cover, else ogImage.
func TestCoverURIs(t *testing.T) {
	c := serve(t, map[string]string{
		"/users/7/likes/albums": `{"result":[{"album":{"id":1,"title":"Al","coverUri":"a.example/al/%%"}}]}`,
		"/users/7/playlists/list": `{"result":[` +
			`{"kind":1,"title":"Pic","owner":{"uid":7},"cover":{"type":"pic","uri":"a.example/pl/%%"}},` +
			`{"kind":2,"title":"Mosaic","owner":{"uid":7},"cover":{"type":"mosaic","itemsUri":["a.example/m1/%%","a.example/m2/%%"]}},` +
			`{"kind":3,"title":"Og","owner":{"uid":7},"ogImage":"a.example/og/%%"}]}`,
		"/users/7/likes/playlists": `{"result":[]}`,
		"/users/7/likes/artists": `{"result":[{"artist":{"id":3,"name":"Cover","cover":{"uri":"a.example/ar/%%"}}},` +
			`{"artist":{"id":4,"name":"Og","ogImage":"a.example/arog/%%"}}]}`,
	})
	ctx := context.Background()
	al, err := c.LikedAlbums(ctx, 7)
	if err != nil || len(al) != 1 || al[0].CoverURI != "a.example/al/%%" {
		t.Fatalf("album %+v %v", al, err)
	}
	own, _, err := c.Playlists(ctx, 7)
	if err != nil || len(own) != 3 {
		t.Fatalf("playlists %+v %v", own, err)
	}
	for i, want := range []string{"a.example/pl/%%", "a.example/m1/%%", "a.example/og/%%"} {
		if own[i].CoverURI != want {
			t.Errorf("playlist %s: cover %q, want %q", own[i].Title, own[i].CoverURI, want)
		}
	}
	ar, err := c.LikedArtists(ctx, 7)
	if err != nil || len(ar) != 2 || ar[0].CoverURI != "a.example/ar/%%" || ar[1].CoverURI != "a.example/arog/%%" {
		t.Fatalf("artists %+v %v", ar, err)
	}
}

func TestTrackArtistIDs(t *testing.T) {
	c := serve(t, map[string]string{"/albums/9/with-tracks": `{"result":{"volumes":[[` +
		`{"id":"1","title":"S","artists":[{"id":3,"name":"A"},{"id":"4","name":"B"}]}]]}}`})
	ts, err := c.AlbumTracks(context.Background(), "9")
	if err != nil || len(ts) != 1 || fmt.Sprint(ts[0].ArtistIDs) != "[3 4]" || fmt.Sprint(ts[0].Artists) != "[A B]" {
		t.Fatalf("%+v %v", ts, err)
	}
}

func TestCoverURL(t *testing.T) {
	if got := CoverURL("a.example/x/%%", "100x100"); got != "https://a.example/x/100x100" {
		t.Fatal(got)
	}
	if CoverURL("", "100x100") != "" {
		t.Fatal("an empty address has a URL")
	}
}

func TestTrackAlbumArtistAndDisc(t *testing.T) {
	var j trackJSON
	err := json.Unmarshal([]byte(`{"id":"1","title":"T","albums":[{"id":1,"title":"Al","artists":[{"name":"Band"}],"trackPosition":{"volume":2,"index":3}}]}`), &j)
	if err != nil {
		t.Fatal(err)
	}
	if tr := j.track(); tr.AlbumArtist != "Band" || tr.Disc != 2 || tr.Number != 3 {
		t.Fatalf("%+v", tr)
	}
	j = trackJSON{} // decoding into the old value would keep the first song's album artists
	if err := json.Unmarshal([]byte(`{"id":"1","title":"T","albums":[{"id":1,"title":"Al","trackPosition":{"volume":1,"index":1}}]}`), &j); err != nil {
		t.Fatal(err)
	}
	if tr := j.track(); tr.AlbumArtist != "" {
		t.Fatalf("album artist %q", tr.AlbumArtist)
	}
}
