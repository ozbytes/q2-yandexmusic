package yandex

import (
	"encoding/json"
	"strings"
	"time"
)

// Track is a song as the app needs it: enough to fetch it, name its file and tag it.
type Track struct {
	ID, AlbumID, Title, Album string
	AlbumArtist               string // the album's own artist, "" when Yandex names none
	Artists                   []string
	ArtistIDs                 []string // in step with Artists
	Year, Number, Disc        int      // Number is the song's place on its disc; Disc counts from 1
	CoverURI                  string
	Duration                  time.Duration
	Available                 bool // false for a song Yandex won't play (rights, region)
	SyncLyrics, TextLyrics    bool // Yandex has timed lyrics for the song, or plain ones
}

// Key is how Yandex names a song in queues and reports: "<id>:<album id>", or the id alone.
func (t Track) Key() string {
	if t.AlbumID == "" {
		return t.ID
	}
	return t.ID + ":" + t.AlbumID
}

// ArtistLine is the song's artists for a tag: "A, B".
func (t Track) ArtistLine() string { return strings.Join(t.Artists, ", ") }

// CoverURL is the song's cover at size (such as "400x400"), "" when it has none.
func (t Track) CoverURL(size string) string { return CoverURL(t.CoverURI, size) }

// CoverURL is the picture at a Yandex cover address (its size written as "%%") at size, such as
// "100x100"; "" for an empty address.
func CoverURL(uri, size string) string {
	if uri == "" {
		return ""
	}
	return "https://" + strings.ReplaceAll(uri, "%%", size)
}

// flexID is an id Yandex sends as a string or a number.
type flexID string

func (f *flexID) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*f = flexID(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexID(n.String())
	return nil
}

// trackJSON is a track as Yandex sends it.
type trackJSON struct {
	ID      flexID `json:"id"`
	Title   string `json:"title"`
	Artists []struct {
		ID   flexID `json:"id"`
		Name string `json:"name"`
	} `json:"artists"`
	Albums []struct {
		ID      flexID `json:"id"`
		Title   string `json:"title"`
		Year    int    `json:"year"`
		Artists []struct {
			Name string `json:"name"`
		} `json:"artists"`
		TrackPosition struct {
			Volume int `json:"volume"`
			Index  int `json:"index"`
		} `json:"trackPosition"`
	} `json:"albums"`
	CoverURI   string `json:"coverUri"`
	DurationMs int64  `json:"durationMs"`
	Available  *bool  `json:"available"`
	LyricsInfo struct {
		Sync bool `json:"hasAvailableSyncLyrics"`
		Text bool `json:"hasAvailableTextLyrics"`
	} `json:"lyricsInfo"`
}

func (j trackJSON) track() Track {
	t := Track{ID: string(j.ID), Title: j.Title, CoverURI: j.CoverURI,
		Duration: time.Duration(j.DurationMs) * time.Millisecond, Available: j.Available == nil || *j.Available,
		SyncLyrics: j.LyricsInfo.Sync, TextLyrics: j.LyricsInfo.Text}
	for _, a := range j.Artists {
		t.Artists = append(t.Artists, a.Name)
		t.ArtistIDs = append(t.ArtistIDs, string(a.ID))
	}
	if len(j.Albums) > 0 {
		a := j.Albums[0]
		t.AlbumID, t.Album, t.Year, t.Number = string(a.ID), a.Title, a.Year, a.TrackPosition.Index
		t.Disc = a.TrackPosition.Volume
		if len(a.Artists) > 0 {
			t.AlbumArtist = a.Artists[0].Name
		}
	}
	return t
}
