package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// The pages for the user's music: liked songs, playlists, albums, artists, the chart, and each
// list of songs, whose rows play the list from the song pressed (play.go). A list is named by a key
// in its rows' context: liked, chart, playlist:<owner>:<kind>, album:<id>, artist:<id> (top songs)
// or search:track:<text>.

// maxListSongs bounds a list held in memory.
// ponytail: a list longer than this is cut there (a 1,000-song list's JSON is a few MB on a 128 MB
// device); fetching and showing it in windows would lift it.
const maxListSongs = 1000

// fetchTracks is the songs of the list key names, and for a playlist its title.
func (d *daemon) fetchTracks(key string) ([]yandex.Track, string, error) {
	c, ctx, uid := d.client(d.readToken()), d.ctx, d.account().UID
	var ts []yandex.Track
	var title string
	var err error
	kind, arg, _ := strings.Cut(key, ":")
	switch kind {
	case "liked":
		var ids []string
		if ids, err = c.LikedTracks(ctx, uid); err == nil {
			ts, err = c.TracksByID(ctx, ids[:min(len(ids), maxListSongs)])
		}
	case "chart":
		ts, err = c.Chart(ctx)
	case "playlist":
		owner, kindNo, ok := strings.Cut(arg, ":")
		o, err1 := strconv.ParseInt(owner, 10, 64)
		k, err2 := strconv.Atoi(kindNo)
		if !ok || err1 != nil || err2 != nil {
			return nil, "", fmt.Errorf("bad playlist %q", arg)
		}
		ts, title, err = c.PlaylistTracks(ctx, o, k, maxListSongs)
	case "album":
		ts, err = c.AlbumTracks(ctx, arg)
	case "artist":
		ts, err = c.ArtistTracks(ctx, arg)
	case "search":
		ts, err = d.searchTracks(strings.TrimPrefix(arg, "track:"))
	default:
		return nil, "", fmt.Errorf("unknown list %q", key)
	}
	if len(ts) > maxListSongs {
		ts = ts[:maxListSongs]
	}
	return ts, title, err
}

// tracksListing is a list of songs as a page: Play All, then a row per song.
func (d *daemon) tracksListing(key string, by time.Time) (listing, error) {
	return d.lists.getBy("tracks\t"+key, by, func() (listing, error) {
		ts, title, err := d.fetchTracks(key)
		if err != nil {
			return listing{}, err
		}
		l := d.language()
		// A row's context is "<index>#<id>#<key>", Play All's "##<key>": the key last, as a search's
		// text may itself hold '#'.
		rows := []q2spot.Row{{Kind: "action", URI: "play", Title: l.t("play_all"), Context: "##" + key}}
		covers := []string{""}
		for _, t := range ts {
			if t.Available { // Download All is offered only when there is a song it could save
				rows = append(rows, q2spot.Row{Kind: "action", URI: "save", Title: l.t("download_all"), Context: "##" + key})
				covers = append(covers, "")
				break
			}
		}
		for i, t := range ts {
			covers = append(covers, t.CoverURI)
			sub := t.ArtistLine()
			if t.Album != "" {
				sub += " · " + t.Album
			}
			if !t.Available {
				rows = append(rows, q2spot.Row{Kind: "info", Title: t.Title, Subtitle: l.t("not_available")})
				continue
			}
			// Position "save" makes holding Play/Pause on the row save the song.
			rows = append(rows, q2spot.Row{Kind: "action", URI: "play", Title: t.Title, Subtitle: sub,
				Context: strconv.Itoa(i) + "#" + t.ID + "#" + key, Position: "save"})
		}
		return listing{rows: rows, tracks: ts, covers: covers, title: title}, nil
	})
}

func (d *daemon) tracksPage(l lang, key, cursor string, by time.Time) q2spot.Reply {
	li, err := d.tracksListing(key, by)
	if err != nil {
		return listFail(l, err)
	}
	r := d.coveredPage(li, cursor, by)
	r.Rows = d.markSaved(l, r.Rows)
	return r
}

// markSaved is rows with "On the card · " put before the subtitle of each song row whose song is
// saved. It works on a copy: the rows come from a listing that is kept and shown again, and a song
// may be saved or deleted between two requests. A song whose file is gone is forgotten.
func (d *daemon) markSaved(l lang, rows []q2spot.Row) []q2spot.Row {
	var out []q2spot.Row
	for i, row := range rows {
		id, ok := songContextID(row.Context)
		if !ok {
			continue
		}
		p, ok := d.saved.path(id)
		if !ok {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			if os.IsNotExist(err) {
				d.saved.forget(id)
			}
			continue
		}
		if out == nil {
			out = append([]q2spot.Row(nil), rows...)
		}
		mark := l.t("on_card")
		if row.Subtitle != "" {
			mark += " · " + row.Subtitle
		}
		out[i].Subtitle = mark
	}
	if out == nil {
		return rows
	}
	return out
}

// songContextID is the song id in a song row's context, "<index>#<id>#<key>".
func songContextID(ctx string) (string, bool) {
	parts := strings.SplitN(ctx, "#", 3)
	if len(parts) != 3 || parts[0] == "" || strings.Trim(parts[0], "0123456789") != "" || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func playlistRow(l lang, p yandex.Playlist) q2spot.Row {
	return q2spot.Row{Kind: "list", URI: "tracks", Title: p.Title, Subtitle: songCount(l, p.Count),
		Context: fmt.Sprintf("playlist:%d:%d", p.Owner, p.Kind), Position: "save"}
}

func albumRow(a yandex.Album) q2spot.Row {
	sub := a.Artist
	if a.Year > 0 {
		sub += " · " + strconv.Itoa(a.Year)
	}
	return q2spot.Row{Kind: "list", URI: "tracks", Title: a.Title, Subtitle: sub, Context: "album:" + a.ID, Position: "save"}
}

func artistRow(a yandex.Artist) q2spot.Row {
	return q2spot.Row{Kind: "list", URI: "artist", Title: a.Name, Context: a.ID}
}

// playlistsPage is Yandex's personal playlists, then the user's own, then those they liked.
func (d *daemon) playlistsPage(l lang, cursor string, by time.Time) q2spot.Reply {
	li, err := d.playlistsListing(l, by)
	if err != nil {
		return listFail(l, err)
	}
	return emptyOr(l, d.coveredPage(li, cursor, by))
}

// playlistsListing is the Playlists page's rows, kept a while.
func (d *daemon) playlistsListing(l lang, by time.Time) (listing, error) {
	return d.lists.getBy("playlists", by, func() (listing, error) {
		c, ctx := d.client(d.readToken()), d.ctx
		personal, err := c.PersonalPlaylists(ctx)
		if err != nil {
			return listing{}, err
		}
		own, liked, err := c.Playlists(ctx, d.account().UID)
		if err != nil {
			return listing{}, err
		}
		var li listing
		for _, set := range [][]yandex.Playlist{personal, own, liked} {
			for _, p := range set {
				li.rows, li.covers = append(li.rows, playlistRow(l, p)), append(li.covers, p.CoverURI)
			}
		}
		return li, nil
	})
}

// albumsPage is the user's liked albums; audiobooks among them are left for the books page.
func (d *daemon) albumsPage(l lang, cursor string, by time.Time) q2spot.Reply {
	li, err := d.lists.getBy("albums", by, func() (listing, error) {
		as, err := d.client(d.readToken()).LikedAlbums(d.ctx, d.account().UID)
		if err != nil {
			return listing{}, err
		}
		var li listing
		for _, a := range as {
			if !a.Book {
				li.rows, li.covers = append(li.rows, albumRow(a)), append(li.covers, a.CoverURI)
			}
		}
		return li, nil
	})
	if err != nil {
		return listFail(l, err)
	}
	return emptyOr(l, d.coveredPage(li, cursor, by))
}

func (d *daemon) artistsPage(l lang, cursor string, by time.Time) q2spot.Reply {
	li, err := d.lists.getBy("artists", by, func() (listing, error) {
		as, err := d.client(d.readToken()).LikedArtists(d.ctx, d.account().UID)
		if err != nil {
			return listing{}, err
		}
		var li listing
		for _, a := range as {
			li.rows, li.covers = append(li.rows, artistRow(a)), append(li.covers, a.CoverURI)
		}
		return li, nil
	})
	if err != nil {
		return listFail(l, err)
	}
	return emptyOr(l, d.coveredPage(li, cursor, by))
}

// artistAlbums is an artist's albums; audiobooks among them are left for the books page.
func (d *daemon) artistAlbums(id string, by time.Time) (listing, error) {
	return d.lists.getBy("artistalbums\t"+id, by, func() (listing, error) {
		as, err := d.client(d.readToken()).ArtistAlbums(d.ctx, id)
		if err != nil {
			return listing{}, err
		}
		var li listing
		for _, a := range as {
			if !a.Book {
				li.rows, li.covers = append(li.rows, albumRow(a)), append(li.covers, a.CoverURI)
			}
		}
		return li, nil
	})
}

// artistPage is an artist's top songs, then their albums.
func (d *daemon) artistPage(l lang, id, cursor string, by time.Time) q2spot.Reply {
	albums, err := d.artistAlbums(id, by)
	if err != nil {
		return listFail(l, err)
	}
	li := listing{rows: append([]q2spot.Row{{Kind: "list", URI: "tracks", Title: l.t("top_songs"), Context: "artist:" + id}}, albums.rows...),
		covers: append([]string{""}, albums.covers...)}
	return d.coveredPage(li, cursor, by)
}

// artistAlbumsPage is an artist's albums alone: the Albums tab of Go to Artist's page.
func (d *daemon) artistAlbumsPage(l lang, id, cursor string, by time.Time) q2spot.Reply {
	li, err := d.artistAlbums(id, by)
	if err != nil {
		return listFail(l, err)
	}
	return emptyOr(l, d.coveredPage(li, cursor, by))
}

// settingsPage is the account, Quality, Language and Sign Out.
func (d *daemon) settingsPage(l lang) q2spot.Reply {
	acct := d.account()
	plus := l.t("no_plus")
	if acct.HasPlus {
		plus = l.t("plus")
	}
	return q2spot.Reply{Rows: []q2spot.Row{
		{Kind: "info", Title: acct.Name, Subtitle: plus},
		{Kind: "action", URI: "quality", Title: l.t("quality_" + readQuality(d.dir, acct.HasPlus))},
		{Kind: "action", URI: "language", Title: l.t("language")},
		{Kind: "action", URI: "signout", Title: l.t("signout")},
	}}
}

// emptyOr is r, or one row saying there is nothing when r has none.
func emptyOr(l lang, r q2spot.Reply) q2spot.Reply {
	if len(r.Rows) == 0 && r.Cursor == "" {
		r.Rows = []q2spot.Row{{Kind: "info", Title: l.t("nothing_here")}}
	}
	return r
}

// cursorArg is a page's cursor: the request's argument after the list's own (Q2 Pod sends it last).
func cursorArg(req q2spot.Request, own int) string {
	if len(req.Args) > own {
		return req.Args[len(req.Args)-1]
	}
	return ""
}
