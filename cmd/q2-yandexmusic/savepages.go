package main

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// save is the op behind holding Play/Pause on a row, and behind Download All. Its argument is the
// row's context: "<index>#<id>#<key>" saves one song of the list key names; "##<key>" and a bare
// key save the whole list. A list saved from a playlist or from Liked Songs is recorded with its
// name and order, so it can become a playlist on the Q2. Without Wi-Fi a list the app holds can
// still be queued; its songs wait.
func (d *daemon) save(l lang, arg string, by time.Time) q2spot.Reply {
	switch d.authState() {
	case authOK, authOffline:
	case authRegion:
		return q2spot.Fail(q2spot.Error, l.t("region"))
	default:
		return q2spot.Fail(q2spot.Login, l.t("signin_first"))
	}
	key, index, id, one := arg, "", "", false
	if rest, ok := strings.CutPrefix(arg, "##"); ok {
		key = rest
	} else if parts := strings.SplitN(arg, "#", 3); len(parts) == 3 && parts[0] != "" && strings.Trim(parts[0], "0123456789") == "" {
		index, id, key, one = parts[0], parts[1], parts[2], true
	}
	li, err := d.tracksListing(key, by)
	if errors.Is(err, errLoading) {
		return q2spot.Fail(q2spot.Unavailable, l.t("still_loading"))
	}
	if err != nil {
		return yandexFail(l, err)
	}
	ts, list, name := li.tracks, "", ""
	var order []string
	if one {
		t, ok := songIn(li.tracks, index, id)
		if !ok || !t.Available {
			return q2spot.Fail(q2spot.Unavailable, l.t("not_available"))
		}
		ts = []yandex.Track{t}
	} else if key == "liked" || strings.HasPrefix(key, "playlist:") {
		list, name = key, l.t("yandex_liked")
		if key != "liked" {
			name = cmp.Or(li.title, l.t("untitled")) // the title the playlist's own fetch read
		}
		for _, t := range li.tracks {
			order = append(order, t.ID)
		}
	}
	n, queued := d.dl.add(ts, list, name, order)
	switch {
	case n > 0:
		return q2spot.Reply{Message: savingText(l, n)}
	case queued > 0:
		return q2spot.Reply{Message: l.t("already_queued")}
	}
	return q2spot.Reply{Message: l.t("already_saved")}
}

// savingText is the toast for n songs queued.
func savingText(l lang, n int) string {
	if n == 1 {
		return l.t("saving_one")
	}
	return fmt.Sprintf(l.t("saving_n"), n)
}

// songIn is the song a row named: at index when it still has that id, else found by its id (the
// list changed since the page showed it).
func songIn(ts []yandex.Track, index, id string) (yandex.Track, bool) {
	if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(ts) && ts[i].ID == id {
		return ts[i], true
	}
	for _, t := range ts {
		if t.ID == id {
			return t, true
		}
	}
	return yandex.Track{}, false
}

// queueCount is the Downloads row's subtitle on the menu: how many songs are being saved or wait,
// and nothing when the queue has none.
func (d *daemon) queueCount(l lang) string {
	cur, _, _, waiting, _, _ := d.dl.snapshot()
	n := len(waiting)
	if cur != nil {
		n++
	}
	if n == 0 {
		return ""
	}
	return songCount(l, n)
}

// permille is how far a download is, from 0 to 1000. A song whose size Yandex didn't give counts
// as not started.
func permille(done, total int64) int {
	if total <= 0 || done <= 0 {
		return 0
	}
	return int(min(done*1000/total, 1000))
}

// downloadsPage is the queue: why it waits (if it does), the Library's line (libraryRows), the song
// being saved, Retry Failed and Clear Queue, then the songs waiting (a press removes one) and the
// failed songs with their reasons (a press tries one again).
//
// While the queue has work the reply is "refresh", so Q2 Pod asks again every 2 seconds and the
// progress moves. A refreshed list can't also page with a cursor, so the page is one reply: it
// shows the first maxShown waiting songs and a line saying how many more wait, and the failed songs
// there is room for in Q2 Pod's rows, with a line saying how many more failed.
// ponytail: songs past the first maxShown can't be seen or removed one by one; paging and refreshing
// in place together would need Q2 Pod to allow both on one reply.
func (d *daemon) downloadsPage(l lang) q2spot.Reply {
	cur, done, total, waiting, failed, stalled := d.dl.snapshot()
	var rows []q2spot.Row
	if stalled != "" {
		rows = append(rows, q2spot.Row{Kind: "info", Title: l.t(stalled)})
	}
	lib := d.libraryRows(l)
	rows = append(rows, lib...)
	if cur != nil {
		pm := permille(done, total)
		pct := fmt.Sprintf("%d%%", pm/10)
		title, sub := cur.Track.Title, pct
		if cur.Book != nil { // the percentage after the book's title
			title, sub = queueText(*cur)
			sub += " · " + pct
		}
		if hasCap("progress") {
			rows = append(rows, q2spot.Row{Kind: "progress", Title: title, Subtitle: sub, Position: strconv.Itoa(pm)})
		} else { // older firmware sends a row's position back as an op, so an info row has none
			rows = append(rows, q2spot.Row{Kind: "info", Title: title, Subtitle: sub})
		}
	}
	if len(failed) > 0 {
		rows = append(rows, q2spot.Row{Kind: "action", URI: "retryall", Title: l.t("retry_failed")})
	}
	if cur != nil || len(waiting) > 0 || len(failed) > 0 {
		rows = append(rows, q2spot.Row{Kind: "action", URI: "clearqueue", Title: l.t("clear_queue")})
	}
	if len(rows) == len(lib) {
		return q2spot.Reply{Rows: append(rows, q2spot.Row{Kind: "info", Title: l.t("queue_empty"), Subtitle: l.t("hold_to_save")})}
	}
	rows = shownSongs(l, rows, waiting, "more_waiting", func(it item) q2spot.Row {
		title, sub := queueText(it)
		return q2spot.Row{Kind: "action", URI: "unqueue", Title: title, Subtitle: sub, Context: it.Track.ID}
	})
	rows = shownSongs(l, rows, failed, "more_failed", func(it item) q2spot.Row {
		title, sub := queueText(it)
		if it.Book == nil {
			sub = it.Err
		} else { // the reason after the book's title
			sub += " · " + it.Err
		}
		return q2spot.Row{Kind: "action", URI: "retry", Title: title, Subtitle: sub, Context: it.Track.ID}
	})
	r := q2spot.Reply{Rows: rows}
	if cur != nil || len(waiting) > 0 {
		r.Message = "refresh"
	}
	return r
}

// queueText is a queued item's title and subtitle on the Downloads page: a song's title over its
// artists, or a chapter's title without the book's in front over the book's title.
func queueText(it item) (title, subtitle string) {
	if it.Book != nil {
		return chapterTitle(it.Book.Title, it.Track.Title), it.Book.Title
	}
	return it.Track.Title, it.Track.ArtistLine()
}

// maxShown is how many waiting songs, and at most how many failed ones, the Downloads page lists.
const maxShown = 40

// shownSongs is rows with a row for each of the songs, up to maxShown and the room left in Q2 Pod's
// rows, and then, when some are left out, a line saying how many more (the text key more).
func shownSongs(l lang, rows []q2spot.Row, songs []item, more string, row func(item) q2spot.Row) []q2spot.Row {
	n := min(len(songs), maxShown, q2spot.MaxRows-len(rows))
	if n < len(songs) {
		n = max(min(n, q2spot.MaxRows-len(rows)-1), 0) // room for the line
	}
	for _, it := range songs[:n] {
		rows = append(rows, row(it))
	}
	if n < len(songs) {
		rows = append(rows, q2spot.Row{Kind: "info", Title: fmt.Sprintf(l.t(more), len(songs)-n)})
	}
	return rows
}

// libraryRows are the Downloads page's lines about the Library: a request waiting for playback to
// stop, its error, or, where the firmware can't be asked, to run Update Library.
func (d *daemon) libraryRows(lg lang) []q2spot.Row {
	d.readLibraryAnswer()
	l := d.lib
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.st.Seq != "":
		return []q2spot.Row{{Kind: "info", Title: lg.t("library_later")}}
	case l.st.Error != "":
		return []q2spot.Row{{Kind: "info", Title: lg.t("library_failed"), Subtitle: l.st.Error}}
	case l.byHand:
		r := q2spot.Row{Kind: "info", Title: lg.t("library_by_hand")}
		if l.wrote {
			r.Subtitle = lg.t("library_import")
		}
		return []q2spot.Row{r}
	}
	return nil
}

// savedArgs is the artist and the cursor of a Saved Songs request, "saved [<artist>] [cursor]". A
// lone argument that is all digits is the cursor of the artists list, unless an artist folder has
// that name.
// ponytail: an artist folder named by digits alone, on a list long enough to page, is taken for
// itself and not for a cursor; a cursor Q2 Pod marks as its own would remove it.
func (d *daemon) savedArgs(req q2spot.Request) (artist, cursor string) {
	switch len(req.Args) {
	case 0:
		return "", ""
	case 1:
		a := req.Args[0]
		if strings.Trim(a, "0123456789") == "" && !d.saved.hasArtist(a) {
			return "", a
		}
		return a, ""
	}
	return req.Args[0], req.Args[len(req.Args)-1]
}

// savedPage is the songs saved to the card: the artists, and for an artist its albums (each a
// folder that Q2 Pod plays from the card, in track order) and the songs saved with no album.
func (d *daemon) savedPage(l lang, artist, cursor string) q2spot.Reply {
	var rows []q2spot.Row
	if artist == "" {
		artists := d.saved.artists()
		if len(artists) > 0 { // first, so it is easy to find; the pages it opens tick songs to delete
			rows = append(rows, q2spot.Row{Kind: "list", URI: "pick", Title: l.t("select_delete")})
		}
		for _, a := range artists {
			rows = append(rows, q2spot.Row{Kind: "list", URI: "saved", Title: a, Context: a})
		}
	} else {
		albums, _ := d.saved.albums(artist)
		dir := filepath.Join(d.saved.root, artist)
		for _, a := range albums {
			rows = append(rows, q2spot.Row{Kind: "local", URI: filepath.ToSlash(filepath.Join(dir, a)) + "/", Title: a, Context: "album"})
		}
		for _, song := range d.saved.artistLoose(artist) {
			rows = append(rows, q2spot.Row{Kind: "local", URI: filepath.ToSlash(song.Path), Title: song.Title})
		}
	}
	if len(rows) == 0 {
		return q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: l.t("saved_empty"), Subtitle: l.t("hold_to_save")}}}
	}
	return page(rows, cursor)
}

// songCount is "n songs" in l, in the form the number takes.
func songCount(l lang, n int) string { return countText(l, n, "n_songs") }

// countText is n in the phrase named by key ("n_songs", "n_chapters") in the form the number takes:
// English has one form for 1 and one for the rest; Russian has three (1 песня, 2 песни, 5 песен),
// chosen by the last two digits. The texts are key+"_one", "_few" and "_many".
func countText(l lang, n int, key string) string {
	form := "_many"
	switch {
	case n%10 == 1 && n%100 != 11:
		form = "_one"
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14):
		form = "_few"
	}
	if l == langEN && n != 1 {
		form = "_many"
	}
	return fmt.Sprintf(l.t(key+form), n)
}
