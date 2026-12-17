package yandex

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Playlist is a playlist to list: its owner and kind name it to Yandex.
type Playlist struct {
	Owner    int64
	Kind     int
	Title    string
	Count    int
	CoverURI string // its cover's address, for CoverURL; "" when it has none
}

// Album is an album to list. Book is an audiobook or a podcast (Yandex keeps both as albums), which
// the music lists leave out; Audiobook is true for audiobooks alone.
type Album struct {
	ID, Title, Artist string
	Year, Count       int
	Book, Audiobook   bool
	CoverURI          string // its cover's address, for CoverURL; "" when it has none
}

// Artist is an artist to list.
type Artist struct{ ID, Name, CoverURI string }

// coverJSON is a cover as Yandex sends it: one picture, or a mosaic of several (a playlist's).
type coverJSON struct {
	URI      string   `json:"uri"`
	ItemsURI []string `json:"itemsUri"`
}

// coverOr is the cover's own picture, else a mosaic's first, else og (the page preview picture).
func coverOr(c *coverJSON, og string) string {
	if c != nil && c.URI != "" {
		return c.URI
	}
	if c != nil && len(c.ItemsURI) > 0 && c.ItemsURI[0] != "" {
		return c.ItemsURI[0]
	}
	return og
}

type playlistJSON struct {
	Title      string `json:"title"`
	Kind       int    `json:"kind"`
	TrackCount int    `json:"trackCount"`
	Owner      struct {
		UID int64 `json:"uid"`
	} `json:"owner"`
	Cover   *coverJSON `json:"cover"`
	OgImage string     `json:"ogImage"`
}

func (p playlistJSON) playlist() Playlist {
	return Playlist{Owner: p.Owner.UID, Kind: p.Kind, Title: p.Title, Count: p.TrackCount,
		CoverURI: coverOr(p.Cover, p.OgImage)}
}

type albumJSON struct {
	ID         flexID `json:"id"`
	Title      string `json:"title"`
	Year       int    `json:"year"`
	TrackCount int    `json:"trackCount"`
	Type       string `json:"type"`
	MetaType   string `json:"metaType"`
	CoverURI   string `json:"coverUri"`
	Artists    []struct {
		Name string `json:"name"`
	} `json:"artists"`
}

func (a albumJSON) album() Album {
	out := Album{ID: string(a.ID), Title: a.Title, Year: a.Year, Count: a.TrackCount,
		Book: a.Type == "audiobook" || a.MetaType == "podcast", Audiobook: a.Type == "audiobook",
		CoverURI: a.CoverURI}
	if len(a.Artists) > 0 {
		out.Artist = a.Artists[0].Name
	}
	return out
}

type artistJSON struct {
	ID      flexID     `json:"id"`
	Name    string     `json:"name"`
	Cover   *coverJSON `json:"cover"`
	OgImage string     `json:"ogImage"`
}

func (a artistJSON) artist() Artist {
	return Artist{ID: string(a.ID), Name: a.Name, CoverURI: coverOr(a.Cover, a.OgImage)}
}

func tracksOf(js []trackJSON) []Track {
	out := make([]Track, 0, len(js))
	for _, j := range js {
		if j.ID != "" {
			out = append(out, j.track())
		}
	}
	return out
}

// TracksByID is the songs with these ids, asked for 100 at a time.
func (c *Client) TracksByID(ctx context.Context, ids []string) ([]Track, error) {
	var out []Track
	for len(ids) > 0 {
		n := min(100, len(ids))
		var js []trackJSON
		if err := c.postFormResult(ctx, "/tracks", url.Values{"track-ids": {strings.Join(ids[:n], ",")},
			"with-positions": {"True"}}, &js); err != nil {
			return nil, err
		}
		out = append(out, tracksOf(js)...)
		ids = ids[n:]
	}
	return out, nil
}

// PlaylistTracks is a playlist's first limit songs, and its title. The playlist is read as ids
// (about 330 bytes a song; with each song's details it is 3 KB a song, and a big playlist passed the
// reply limit), and its songs fetched in batches.
func (c *Client) PlaylistTracks(ctx context.Context, owner int64, kind, limit int) ([]Track, string, error) {
	var r struct {
		Title  string `json:"title"`
		Tracks []struct {
			ID      flexID `json:"id"`
			AlbumID flexID `json:"albumId"`
		} `json:"tracks"`
	}
	if err := c.get(ctx, fmt.Sprintf("/users/%d/playlists/%d?rich-tracks=false", owner, kind), &r); err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, min(len(r.Tracks), limit))
	for _, t := range r.Tracks {
		if len(ids) == limit {
			break
		}
		id := string(t.ID)
		if t.AlbumID != "" {
			id += ":" + string(t.AlbumID)
		}
		ids = append(ids, id)
	}
	ts, err := c.TracksByID(ctx, ids)
	return ts, r.Title, err
}

// AlbumTracks is an album's songs, disc after disc.
func (c *Client) AlbumTracks(ctx context.Context, id string) ([]Track, error) {
	var r struct {
		Volumes [][]trackJSON `json:"volumes"`
	}
	if err := c.get(ctx, "/albums/"+url.PathEscape(id)+"/with-tracks", &r); err != nil {
		return nil, err
	}
	var out []Track
	for _, v := range r.Volumes {
		out = append(out, tracksOf(v)...)
	}
	return out, nil
}

// ArtistTracks is an artist's most played songs.
func (c *Client) ArtistTracks(ctx context.Context, id string) ([]Track, error) {
	var r struct {
		Tracks []trackJSON `json:"tracks"`
	}
	if err := c.get(ctx, "/artists/"+url.PathEscape(id)+"/tracks?page=0&page-size=50", &r); err != nil {
		return nil, err
	}
	return tracksOf(r.Tracks), nil
}

// ArtistAlbums is an artist's own albums, oldest first.
func (c *Client) ArtistAlbums(ctx context.Context, id string) ([]Album, error) {
	var r struct {
		Albums []albumJSON `json:"albums"`
	}
	if err := c.get(ctx, "/artists/"+url.PathEscape(id)+"/direct-albums?sort-by=year&page=0&page-size=50", &r); err != nil {
		return nil, err
	}
	out := make([]Album, 0, len(r.Albums))
	for _, a := range r.Albums {
		out = append(out, a.album())
	}
	return out, nil
}

// Chart is Yandex's chart: its 100 most played songs.
func (c *Client) Chart(ctx context.Context) ([]Track, error) {
	var r struct {
		Chart struct {
			Tracks []struct {
				Track trackJSON `json:"track"`
			} `json:"tracks"`
		} `json:"chart"`
	}
	if err := c.get(ctx, "/landing3/chart", &r); err != nil {
		return nil, err
	}
	js := make([]trackJSON, len(r.Chart.Tracks))
	for i, t := range r.Chart.Tracks {
		js[i] = t.Track
	}
	return tracksOf(js), nil
}

// Playlists is the user's own playlists and those they have liked.
func (c *Client) Playlists(ctx context.Context, uid int64) (own, liked []Playlist, err error) {
	user := strconv.FormatInt(uid, 10)
	var mine []playlistJSON
	if err := c.get(ctx, "/users/"+user+"/playlists/list", &mine); err != nil {
		return nil, nil, err
	}
	for _, p := range mine {
		own = append(own, p.playlist())
	}
	var theirs []struct {
		Playlist playlistJSON `json:"playlist"`
	}
	if err := c.get(ctx, "/users/"+user+"/likes/playlists", &theirs); err != nil {
		return nil, nil, err
	}
	for _, p := range theirs {
		liked = append(liked, p.Playlist.playlist())
	}
	return own, liked, nil
}

// PersonalPlaylists is the playlists Yandex makes for the user, such as Премьера and Дежавю.
func (c *Client) PersonalPlaylists(ctx context.Context) ([]Playlist, error) {
	var r struct {
		Blocks []struct {
			Entities []struct {
				Data struct {
					Data playlistJSON `json:"data"`
				} `json:"data"`
			} `json:"entities"`
		} `json:"blocks"`
	}
	if err := c.get(ctx, "/landing3?blocks=personalplaylists", &r); err != nil {
		return nil, err
	}
	var out []Playlist
	for _, b := range r.Blocks {
		for _, e := range b.Entities {
			if p := e.Data.Data; p.Kind != 0 && p.Owner.UID != 0 {
				out = append(out, p.playlist())
			}
		}
	}
	return out, nil
}

// LikedAlbums is the albums the user has liked, audiobooks among them marked Book.
func (c *Client) LikedAlbums(ctx context.Context, uid int64) ([]Album, error) {
	var r []struct {
		Album albumJSON `json:"album"`
	}
	if err := c.get(ctx, "/users/"+strconv.FormatInt(uid, 10)+"/likes/albums?rich=true", &r); err != nil {
		return nil, err
	}
	out := make([]Album, 0, len(r))
	for _, a := range r {
		out = append(out, a.Album.album())
	}
	return out, nil
}

// LikedArtists is the artists the user has liked. Yandex sends each wrapped or bare.
func (c *Client) LikedArtists(ctx context.Context, uid int64) ([]Artist, error) {
	var r []struct {
		artistJSON
		Artist *artistJSON `json:"artist"`
	}
	if err := c.get(ctx, "/users/"+strconv.FormatInt(uid, 10)+"/likes/artists?with-timestamps=true", &r); err != nil {
		return nil, err
	}
	out := make([]Artist, 0, len(r))
	for _, a := range r {
		j := a.artistJSON
		if a.Artist != nil {
			j = *a.Artist
		}
		if j.ID != "" {
			out = append(out, j.artist())
		}
	}
	return out, nil
}
