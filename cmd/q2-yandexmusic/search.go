package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// Search, from Q2 Pod's keyboard (the menu's search row; the title bar's magnifying glass on Q2
// Pod 1.7.3 and later). The keyboard types Latin letters only, and Yandex finds Cyrillic names from
// them ("kino" finds КИНО), so the text goes to Yandex as typed. A search is kept as a list: its
// summary, and each kind's results.

const searchMax = 100 // results of one kind, at most (10 a page)

// searchPage is the best match, then a row for each kind found, with how many there are.
func (d *daemon) searchPage(l lang, text string, by time.Time) q2spot.Reply {
	if strings.TrimSpace(text) == "" {
		return q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: l.t("nothing_found")}}}
	}
	res, err := d.client(d.readToken()).Search(d.ctx, text, "all", 0)
	if err != nil {
		return yandexFail(l, err)
	}
	var li listing // the best match has its cover; the rows for each kind have none
	add := func(row q2spot.Row, cover string) {
		li.rows, li.covers = append(li.rows, row), append(li.covers, cover)
	}
	switch res.Best {
	case "artist":
		add(artistRow(res.BestArtist), res.BestArtist.CoverURI)
	case "album":
		if !res.BestAlbum.Book {
			add(albumRow(res.BestAlbum), res.BestAlbum.CoverURI)
		}
	case "playlist":
		add(playlistRow(l, res.BestPlaylist), res.BestPlaylist.CoverURI)
	case "track":
		t := res.BestTrack
		add(q2spot.Row{Kind: "action", URI: "play", Title: t.Title, Subtitle: t.ArtistLine(),
			Context: "0#" + t.ID + "#search:track:" + text, Position: "save"}, t.CoverURI)
	}
	for _, k := range []struct{ kind, key string }{{"track", "found_songs"}, {"artist", "found_artists"},
		{"album", "found_albums"}, {"playlist", "found_playlists"}} {
		if n := res.Totals[k.kind]; n > 0 {
			add(q2spot.Row{Kind: "list", URI: "found", Title: fmt.Sprintf(l.t(k.key), n), Context: k.kind + ":" + text}, "")
		}
	}
	if len(li.rows) == 0 {
		return q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: l.t("nothing_found")}}}
	}
	r := d.coveredPage(li, "", by)
	r.Rows = d.markSaved(l, r.Rows)
	return r
}

// foundPage is one kind of a search's results: songs as a playable list, else rows to open.
func (d *daemon) foundPage(l lang, arg, cursor string, by time.Time) q2spot.Reply {
	kind, text, _ := strings.Cut(arg, ":")
	if kind == "track" {
		return d.tracksPage(l, "search:track:"+text, cursor, by)
	}
	li, err := d.lists.getBy("found\t"+arg, by, func() (listing, error) {
		c := d.client(d.readToken())
		var li listing
		for page := 0; len(li.rows) < searchMax; page++ {
			r, err := c.Search(d.ctx, text, kind, page)
			if err != nil {
				return listing{}, err
			}
			before := len(li.rows)
			switch kind { // only the kind asked for, whatever else the reply holds
			case "album":
				for _, a := range r.Albums {
					li.rows, li.covers = append(li.rows, albumRow(a)), append(li.covers, a.CoverURI)
				}
			case "artist":
				for _, a := range r.Artists {
					li.rows, li.covers = append(li.rows, artistRow(a)), append(li.covers, a.CoverURI)
				}
			case "playlist":
				for _, p := range r.Playlists {
					li.rows, li.covers = append(li.rows, playlistRow(l, p)), append(li.covers, p.CoverURI)
				}
			}
			if len(li.rows) == before || len(li.rows) >= r.Totals[kind] {
				break
			}
		}
		return li, nil
	})
	if err != nil {
		return listFail(l, err)
	}
	return emptyOr(l, d.coveredPage(li, cursor, by))
}

// searchTracks is the songs a search finds, page after page, up to searchMax.
func (d *daemon) searchTracks(text string) ([]yandex.Track, error) {
	c := d.client(d.readToken())
	var out []yandex.Track
	for page := 0; len(out) < searchMax; page++ {
		r, err := c.Search(d.ctx, text, "track", page)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Tracks...)
		if len(r.Tracks) == 0 || len(out) >= r.Totals["track"] {
			break
		}
	}
	return out, nil
}
