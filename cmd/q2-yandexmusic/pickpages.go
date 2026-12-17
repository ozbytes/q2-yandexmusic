package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
)

// Picking saved songs and books to delete. Saved Songs has a Select to Delete row, which opens the
// saved artists, albums and songs again with a tick on each song (Q2 Pod's switch rows; plain rows
// that say "Selected" on firmware without them). A tick row can't also open a page, so artists and
// albums stay rows that open the next level, each with a Select All row for the whole of it. Saved
// Books has its own Select to Delete row, with a tick on each whole book; the artists' page offers
// the same books through a Books row. Delete Selected then opens a page that says how much will go
// before anything does.

// pickKeep is how long a selection lasts untouched. Picks made a while ago and forgotten must not
// be deleted by a press today.
var pickKeep = 10 * time.Minute

// picks is the selection: the ids of the saved songs and chapters ticked for deleting. It lives in memory only,
// so it ends with the app.
type picks struct {
	mu      sync.Mutex
	ids     map[string]bool
	touched time.Time // when it last changed
}

func newPicks() *picks { return &picks{ids: map[string]bool{}} }

// fresh drops a selection left untouched for pickKeep. Called with mu held, before every use.
func (p *picks) fresh() {
	if len(p.ids) > 0 && time.Since(p.touched) > pickKeep {
		p.ids = map[string]bool{}
	}
}

// set picks the ids (on) or clears them.
func (p *picks) set(ids []string, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fresh()
	for _, id := range ids {
		if on {
			p.ids[id] = true
		} else {
			delete(p.ids, id)
		}
	}
	p.touched = time.Now()
}

func (p *picks) has(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fresh()
	return p.ids[id]
}

func (p *picks) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fresh()
	return len(p.ids)
}

// list is the picked ids, sorted.
func (p *picks) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fresh()
	out := make([]string, 0, len(p.ids))
	for id := range p.ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// take is the picked ids, with the selection emptied in the same step: what a delete acts on, so
// a second press finds nothing.
func (p *picks) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fresh()
	out := make([]string, 0, len(p.ids))
	for id := range p.ids {
		out = append(out, id)
	}
	sort.Strings(out)
	p.ids = map[string]bool{}
	return out
}

func (p *picks) clear() {
	p.mu.Lock()
	p.ids = map[string]bool{}
	p.mu.Unlock()
}

// pickedUnder are the picked songs or chapters saved in dir or its folders.
func (d *daemon) pickedUnder(dir string) []string {
	var ids []string
	prefix := dir + string(filepath.Separator)
	for _, id := range d.picks.list() {
		if p, ok := d.saved.path(id); ok && strings.HasPrefix(p, prefix) {
			ids = append(ids, id)
		}
	}
	return ids
}

// pickWhere splits a select page's place, "", "<artist>" or "<artist>/<album>". ok is false for a
// place that isn't made of plain folder names, which lists nothing.
func pickWhere(where string) (artist, album string, ok bool) {
	if where == "" {
		return "", "", true
	}
	artist, album, both := strings.Cut(where, "/")
	if !plainName(artist) || (both && !plainName(album)) {
		return "", "", false
	}
	return artist, album, true
}

// pickArgs is the place and the cursor of a select page's request, "pick [<place>] [cursor]". As
// with Saved Songs, a lone argument that is all digits is the cursor of the artists list, unless
// an artist folder has that name.
func (d *daemon) pickArgs(req q2spot.Request) (where, cursor string) {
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

// tickRow is a song's row on a select page: a press sends "tick <id>".
func (d *daemon) tickRow(l lang, song savedSong) q2spot.Row {
	return switchRow(l, "tick", song.Title, song.ID, d.picks.has(song.ID))
}

// switchRow is a row that ticks something on a select page: a switch where Q2 Pod has them, else a
// row that says "Selected" when it is. Either way a press sends "<uri> <context>" and the page is
// asked again.
func switchRow(l lang, uri, title, context string, on bool) q2spot.Row {
	if hasCap("switch") {
		state := "off"
		if on {
			state = "on"
		}
		return q2spot.Row{Kind: "switch", URI: uri, Title: title, Subtitle: state, Context: context}
	}
	row := q2spot.Row{Kind: "action", URI: uri, Title: title, Context: context}
	if on {
		row.Subtitle = l.t("picked")
	}
	return row
}

// pickedText says how much these picked ids are: "41 songs", "26 chapters", or "41 songs, 26
// chapters" when both are picked; "" for none. An id is a chapter when its saved file is one of the
// app's chapters; anything else counts as a song.
func (d *daemon) pickedText(l lang, ids []string) string {
	songs, chapters := 0, 0
	for _, id := range ids {
		if p, ok := d.saved.path(id); ok && d.saved.isChapter(p) {
			chapters++
		} else {
			songs++
		}
	}
	var parts []string
	if songs > 0 {
		parts = append(parts, songCount(l, songs))
	}
	if chapters > 0 {
		parts = append(parts, chaptersText(l, chapters))
	}
	return strings.Join(parts, ", ")
}

// pickHead is the rows every select page starts with once something is picked: Delete Selected,
// which says how much is picked, and Clear Selection. With nothing picked there are none.
func (d *daemon) pickHead(l lang) []q2spot.Row {
	ids := d.picks.list()
	if len(ids) == 0 {
		return nil
	}
	return []q2spot.Row{
		{Kind: "list", URI: "todelete", Title: fmt.Sprintf(l.t("delete_selected"), d.pickedText(l, ids))},
		{Kind: "action", URI: "unpick", Title: l.t("clear_selection")},
	}
}

// pickPage is a select page: the artists, after a Books row when a book is saved; an artist's
// albums and loose songs; or an album's songs. Each starts with the rows of pickHead.
func (d *daemon) pickPage(l lang, where, cursor string) q2spot.Reply {
	rows := d.pickHead(l)
	head := len(rows)
	artist, album, ok := pickWhere(where)
	switch {
	case !ok:
	case artist == "":
		if d.saved.hasBooks() {
			rows = append(rows, q2spot.Row{Kind: "list", URI: "pickbooks", Title: l.t("books"),
				Subtitle: d.pickedText(l, d.pickedUnder(d.saved.books))})
		}
		for _, a := range d.saved.artists() {
			rows = append(rows, q2spot.Row{Kind: "list", URI: "pick", Title: a, Context: a,
				Subtitle: d.pickedText(l, d.pickedUnder(filepath.Join(d.saved.root, a)))})
		}
	case album == "":
		albums, _ := d.saved.albums(artist)
		loose := d.saved.artistLoose(artist)
		if len(albums)+len(loose) > 0 {
			rows = append(rows, d.allRow(l, where, d.saved.artistIDs(artist)))
		}
		for _, a := range albums {
			rows = append(rows, q2spot.Row{Kind: "list", URI: "pick", Title: a, Context: artist + "/" + a,
				Subtitle: d.pickedText(l, d.pickedUnder(filepath.Join(d.saved.root, artist, a)))})
		}
		for _, song := range loose {
			rows = append(rows, d.tickRow(l, song))
		}
	default:
		songs := d.saved.albumSongs(artist, album)
		if len(songs) > 0 {
			rows = append(rows, d.allRow(l, where, d.saved.albumIDs(artist, album)))
		}
		for _, song := range songs {
			rows = append(rows, d.tickRow(l, song))
		}
	}
	if len(rows) == head {
		rows = append(rows, q2spot.Row{Kind: "info", Title: l.t("saved_empty")})
	}
	return page(rows, cursor)
}

// allRow is a place's Select All row, or Clear All once every one of its songs is picked.
func (d *daemon) allRow(l lang, where string, ids []string) q2spot.Row {
	title := l.t("select_all")
	if d.allPicked(ids) {
		title = l.t("clear_all")
	}
	return q2spot.Row{Kind: "action", URI: "tickall", Title: title, Context: where}
}

func (d *daemon) allPicked(ids []string) bool {
	for _, id := range ids {
		if !d.picks.has(id) {
			return false
		}
	}
	return len(ids) > 0
}

// tick picks or clears one saved song. Only a song the app has saved can be picked. The reply has
// no message: Q2 Pod shows a message as a toast before it asks the page again, which would hold
// the tick back.
func (d *daemon) tick(id string) q2spot.Reply {
	if _, ok := d.saved.path(id); ok {
		d.picks.set([]string{id}, !d.picks.has(id))
	}
	return q2spot.Reply{}
}

// pickBooksPage is the select page of the saved books, after the rows of pickHead: a tick row for
// each book folder that holds the app's chapters, on when all its chapters are picked.
func (d *daemon) pickBooksPage(l lang, cursor string) q2spot.Reply {
	rows := d.pickHead(l)
	head := len(rows)
	for _, b := range d.saved.savedBooks() {
		rows = append(rows, switchRow(l, "tickbook", b.Dir, b.Dir, d.allPicked(b.IDs)))
	}
	if len(rows) == head {
		rows = append(rows, q2spot.Row{Kind: "info", Title: l.t("saved_books_empty")})
	}
	return page(rows, cursor)
}

// tickBook picks all the chapters of the book in folder dir, or clears them when all are picked
// already. Only a folder name that savedBooks lists counts, so a request can tick nothing but the
// app's own chapters; anything else changes nothing. Like tick, the reply has no message.
func (d *daemon) tickBook(dir string) q2spot.Reply {
	if !plainName(dir) {
		return q2spot.Reply{}
	}
	for _, b := range d.saved.savedBooks() {
		if b.Dir == dir {
			d.picks.set(b.IDs, !d.allPicked(b.IDs))
			break
		}
	}
	return q2spot.Reply{}
}

// tickAll picks every song of an artist or an album, or clears them when all are picked already.
func (d *daemon) tickAll(where string) q2spot.Reply {
	artist, album, ok := pickWhere(where)
	if !ok || artist == "" {
		return q2spot.Reply{}
	}
	ids := d.saved.artistIDs(artist)
	if album != "" {
		ids = d.saved.albumIDs(artist, album)
	}
	d.picks.set(ids, !d.allPicked(ids))
	return q2spot.Reply{}
}

// toDeletePage asks before deleting: how many songs and chapters will go, and from where when that is a few
// folders. Delete is its one action; Return leaves the page with nothing deleted.
func (d *daemon) toDeletePage(l lang) q2spot.Reply {
	ids := d.picks.list()
	if len(ids) == 0 {
		return q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: l.t("nothing_picked")}}}
	}
	return q2spot.Reply{Rows: []q2spot.Row{
		{Kind: "info", Title: fmt.Sprintf(l.t("delete_ask"), d.pickedText(l, ids)), Subtitle: d.pickedFrom(ids)},
		{Kind: "action", URI: "deletepicked", Title: l.t("delete_now")},
		{Kind: "info", Title: l.t("delete_back")},
	}}
}

// pickedFrom names the folders the picked songs and chapters are in ("Artist — Album", or a book's
// folder), when they are three or fewer; otherwise "".
func (d *daemon) pickedFrom(ids []string) string {
	seen := map[string]bool{}
	var names []string
	for _, id := range ids {
		p, ok := d.saved.path(id)
		if !ok {
			continue
		}
		name := d.saved.label(p)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
		if len(names) > 3 {
			return ""
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// deletePicked deletes the selection. The selection is emptied in the same step it is read, so a
// second press finds nothing to delete. The files are removed by the library's goroutine (see
// deleteLater), which then tidies the playlists and asks Q2 Pod to read its Library again.
func (d *daemon) deletePicked(l lang) q2spot.Reply {
	ids := d.picks.take()
	if len(ids) == 0 {
		return q2spot.Reply{Message: l.t("nothing_picked")}
	}
	text := d.pickedText(l, ids) // counted before the delete starts and the index forgets the files
	d.deleteLater(ids)
	return q2spot.Reply{Message: fmt.Sprintf(l.t("deleting_n"), text)}
}
