package yandex

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
)

// SearchResult is one search: the best match (Best names its kind: "track", "album", "artist" or
// "playlist", and the matching Best field holds it), the first page of each kind, and how many of
// each there are in all. Audiobooks among the albums are left out.
type SearchResult struct {
	Best         string
	BestTrack    Track
	BestAlbum    Album
	BestArtist   Artist
	BestPlaylist Playlist
	Tracks       []Track
	Albums       []Album
	Artists      []Artist
	Playlists    []Playlist
	Totals       map[string]int
}

// Search searches Yandex Music for text: kind "all" for every kind, or one of "track", "album",
// "artist" and "playlist", page by page (from 0, 10 a page).
func (c *Client) Search(ctx context.Context, text, kind string, page int) (SearchResult, error) {
	var r struct {
		Best struct {
			Type   string          `json:"type"`
			Result json.RawMessage `json:"result"`
		} `json:"best"`
		Tracks struct {
			Total   int         `json:"total"`
			Results []trackJSON `json:"results"`
		} `json:"tracks"`
		Albums struct {
			Total   int         `json:"total"`
			Results []albumJSON `json:"results"`
		} `json:"albums"`
		Artists struct {
			Total   int          `json:"total"`
			Results []artistJSON `json:"results"`
		} `json:"artists"`
		Playlists struct {
			Total   int            `json:"total"`
			Results []playlistJSON `json:"results"`
		} `json:"playlists"`
	}
	q := url.Values{"text": {text}, "type": {kind}, "page": {strconv.Itoa(page)}, "nocorrect": {"false"}}
	if err := c.get(ctx, "/search?"+q.Encode(), &r); err != nil {
		return SearchResult{}, err
	}
	out := SearchResult{Best: r.Best.Type, Tracks: tracksOf(r.Tracks.Results), Totals: map[string]int{
		"track": r.Tracks.Total, "album": r.Albums.Total, "artist": r.Artists.Total, "playlist": r.Playlists.Total}}
	for _, a := range r.Albums.Results {
		if a := a.album(); !a.Book {
			out.Albums = append(out.Albums, a)
		}
	}
	for _, a := range r.Artists.Results {
		out.Artists = append(out.Artists, a.artist())
	}
	for _, p := range r.Playlists.Results {
		out.Playlists = append(out.Playlists, p.playlist())
	}
	switch r.Best.Type {
	case "track":
		var j trackJSON
		json.Unmarshal(r.Best.Result, &j)
		out.BestTrack = j.track()
	case "album":
		var j albumJSON
		json.Unmarshal(r.Best.Result, &j)
		out.BestAlbum = j.album()
	case "artist":
		var j artistJSON
		json.Unmarshal(r.Best.Result, &j)
		out.BestArtist = j.artist()
	case "playlist":
		var j playlistJSON
		json.Unmarshal(r.Best.Result, &j)
		out.BestPlaylist = j.playlist()
	}
	return out, nil
}
