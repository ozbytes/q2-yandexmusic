package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// The Books pages: the user's liked audiobooks, a search for more, a book's chapters, and the books
// saved on the card. A book is only ever saved, chapter by chapter, into its folder under
// "Audiobooks/" (bookfiles.go); a chapter is never streamed. A saved chapter's row plays the book's
// folder from that chapter, so Q2 Pod keeps the place and the speed as it does from its Library.

// bookBytesPerSecond is how big a chapter's file is per second of it: Yandex gives books as MP3 at
// about 192 kbit/s, and the chapter list gives lengths but no sizes.
const bookBytesPerSecond = 24000

// booksPage is Search Books, the last search's results, Saved Books when a book is on the card,
// then the liked books. The first three rows are made at each request and come on the first
// window only; a later window's cursor counts the liked books alone, so a row that comes or goes
// at the top between two windows doesn't shift the list. When the liked books can't be shown, the
// first rows still are, with the line that says why.
func (d *daemon) booksPage(l lang, cursor string, by time.Time) q2spot.Reply {
	li, err := d.lists.getBy("books", by, func() (listing, error) {
		bs, err := d.client(d.readToken()).LikedBooks(d.ctx, d.account().UID)
		return listing{books: bs}, err
	})
	if cursor != "" {
		if err != nil {
			return listFail(l, err)
		}
		return d.coveredPage(d.bookRows(l, li.books), cursor, by)
	}
	var top []q2spot.Row
	if hasCap("field") {
		top = append(top, q2spot.Row{Kind: "field", URI: "books", Title: l.t("search_books"), Context: "find"})
	} else { // older firmware has no box to type the text in
		top = append(top, q2spot.Row{Kind: "info", Title: l.t("needs_firmware")})
	}
	d.mu.Lock()
	query := d.bookQuery
	d.mu.Unlock()
	if query != "" {
		top = append(top, q2spot.Row{Kind: "list", URI: "bookfound", Title: fmt.Sprintf(l.t("books_found"), query), Context: query})
	}
	if d.saved.hasBooks() {
		top = append(top, q2spot.Row{Kind: "list", URI: "savedbooks", Title: l.t("saved_books")})
	}
	if err != nil {
		r := listFail(l, err)
		if len(r.Rows) == 0 { // a refusal: its message becomes the line
			r = q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: r.Message}}}
		}
		r.Rows = append(top, r.Rows...)
		return r
	}
	books := d.bookRows(l, li.books)
	all := listing{rows: append(top, books.rows...), covers: append(make([]string, len(top)), books.covers...)}
	r := d.coveredPage(all, "", by)
	if r.Cursor != "" {
		n, _ := strconv.Atoi(r.Cursor)
		r.Cursor = strconv.Itoa(n - len(top))
	}
	return r
}

// bookRows is a row for each book, with its cover: a press opens the book, a held Play/Pause
// saves it whole. The subtitle is the narrator, then how many chapters are on the card, if any.
func (d *daemon) bookRows(l lang, bs []yandex.Album) listing {
	var li listing
	counts := d.saved.chapterCounts()
	for _, b := range bs {
		sub := b.Artist
		if n := counts[b.ID]; n > 0 {
			if sub != "" {
				sub += " · "
			}
			sub += fmt.Sprintf(l.t("n_of_on_card"), n, b.Count)
		}
		li.rows = append(li.rows, q2spot.Row{Kind: "list", URI: "book", Title: b.Title, Subtitle: sub, Context: b.ID, Position: "savebook"})
		li.covers = append(li.covers, b.CoverURI)
	}
	return li
}

// bookFoundPage is the books a search finds, page after page up to searchMax books or searchMax/10
// pages, whichever comes first.
func (d *daemon) bookFoundPage(l lang, text, cursor string, by time.Time) q2spot.Reply {
	if strings.TrimSpace(text) == "" {
		return q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: l.t("nothing_found")}}}
	}
	li, err := d.lists.getBy("found\tbook:"+text, by, func() (listing, error) {
		c := d.client(d.readToken())
		var li listing
		// The pages are capped too: the total counts podcasts, so a search whose every page holds a
		// book or two would otherwise ask for page after page.
		for page := 0; len(li.books) < searchMax && page < searchMax/10; page++ {
			bs, total, err := c.SearchBooks(d.ctx, text, page)
			if err != nil {
				return listing{}, err
			}
			li.books = append(li.books, bs...)
			// The total counts podcasts too, which are left out: a page with no book ends the search.
			// ponytail: a page holding only podcasts ends it too, though later pages may hold books;
			// counting each page's raw results against the total (SearchBooks would return how many
			// results the page had) would let the search go on past such a page.
			if len(bs) == 0 || len(li.books) >= total {
				break
			}
		}
		return li, nil
	})
	if err != nil {
		return listFail(l, err)
	}
	if len(li.books) == 0 {
		return q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: l.t("nothing_found")}}}
	}
	return d.coveredPage(d.bookRows(l, li.books), cursor, by)
}

// bookListing is the book with this id and its chapters, kept a while.
func (d *daemon) bookListing(id string, by time.Time) (listing, error) {
	return d.lists.getBy("book\t"+id, by, func() (listing, error) {
		b, err := d.client(d.readToken()).Book(d.ctx, id)
		return listing{book: b}, err
	})
}

// bookPage is Download Book, with how many chapters it would save and about how big they are, then
// each chapter in order: one on the card plays the book's folder from there; one in the queue or
// that Yandex won't play says so; any other queues itself when pressed or when Play/Pause is held
// on it. A chapter is on the card only as the app's chapter file in a book's folder: the same
// track saved as a song, under "Yandex Music/", is not one of the book's.
func (d *daemon) bookPage(l lang, id, cursor string, by time.Time) q2spot.Reply {
	li, err := d.bookListing(id, by)
	if errors.Is(err, yandex.ErrNotBook) {
		return q2spot.Fail(q2spot.Unavailable, l.t("not_available"))
	}
	if err != nil {
		return listFail(l, err)
	}
	b := li.book
	n, secs := 0, int64(0)
	for _, ch := range b.Chapters {
		if ch.Available {
			n++
			secs += int64(ch.Duration / time.Second)
		}
	}
	rows := []q2spot.Row{{Kind: "action", URI: "savebook", Title: l.t("download_book"), Context: b.ID,
		Subtitle: fmt.Sprintf(l.t("book_size"), chaptersText(l, n), sizeText(l, secs*bookBytesPerSecond))}}
	queued := d.dl.queued()
	// ponytail: every saved chapter's file is checked at each request, also those outside the window
	// shown; a book of a few hundred chapters is a few hundred stats on the card. Making the rows of
	// the window alone would remove it.
	for _, ch := range b.Chapters {
		title := chapterTitle(b.Title, ch.Title)
		if p, ok := d.saved.path(ch.ID); ok && d.saved.isChapter(p) && exists(p) {
			rows = append(rows, q2spot.Row{Kind: "local", URI: filepath.ToSlash(p), Title: title, Subtitle: l.t("on_card"), Context: "album"})
			continue
		}
		switch {
		case queued[ch.ID]:
			rows = append(rows, q2spot.Row{Kind: "info", Title: title, Subtitle: l.t("in_queue")})
		case !ch.Available:
			rows = append(rows, q2spot.Row{Kind: "info", Title: title, Subtitle: l.t("not_available")})
		default:
			mins := max(int((ch.Duration+30*time.Second)/time.Minute), 1)
			rows = append(rows, q2spot.Row{Kind: "action", URI: "savebook", Title: title,
				Subtitle: fmt.Sprintf(l.t("n_min"), mins), Context: b.ID + "#" + ch.ID, Position: "savebook"})
		}
	}
	return page(rows, cursor)
}

// saveBook queues a book's chapters: "<book id>" the whole book, "<book id>#<chapter id>" one
// chapter. The whole book is queued only when the card has room for the chapters it adds, as
// estimated from their length, on top of the queue's own floor; one chapter is left to that floor.
func (d *daemon) saveBook(l lang, arg string, by time.Time) q2spot.Reply {
	switch d.authState() {
	case authOK, authOffline:
	case authRegion:
		return q2spot.Fail(q2spot.Error, l.t("region"))
	default:
		return q2spot.Fail(q2spot.Login, l.t("signin_first"))
	}
	// With the card lent to USB storage every folder looks missing, so a book could be given a folder
	// name the user's own folder already has.
	if !cardReady() {
		return q2spot.Fail(q2spot.Unavailable, l.t("card_away"))
	}
	id, chapter, one := strings.Cut(arg, "#")
	li, err := d.bookListing(id, by)
	switch {
	case errors.Is(err, errLoading):
		return q2spot.Fail(q2spot.Unavailable, l.t("still_loading"))
	case errors.Is(err, yandex.ErrNotBook):
		return q2spot.Fail(q2spot.Unavailable, l.t("not_available"))
	case err != nil:
		return yandexFail(l, err)
	}
	b := li.book
	ts := b.Chapters
	if one {
		ts = nil
		for _, ch := range b.Chapters {
			if ch.ID == chapter && ch.Available {
				ts = []yandex.Track{ch}
			}
		}
		if ts == nil {
			return q2spot.Fail(q2spot.Unavailable, l.t("not_available"))
		}
	} else if !anyAvailable(b.Chapters) {
		return q2spot.Fail(q2spot.Unavailable, l.t("not_available"))
	} else if need := d.bookBytesToAdd(b); need > 0 {
		// A free-space read that fails doesn't stop the book: the queue checks again before each chapter.
		if free, err := freeBytes(filepath.Dir(d.dir)); err == nil && free < need+minFree {
			return q2spot.Fail(q2spot.Unavailable, fmt.Sprintf(l.t("no_room"), sizeText(l, need)))
		}
	}
	dir := d.saved.bookDir(b)
	if dir == "" {
		return q2spot.Fail(q2spot.Unavailable, l.t("not_available"))
	}
	n, queued := d.dl.addChapters(ts, bookRef{ID: b.ID, Title: b.Title, Dir: dir})
	switch {
	case n > 0:
		return q2spot.Reply{Message: fmt.Sprintf(l.t("saving_chapters"), chaptersText(l, n))}
	case queued > 0:
		return q2spot.Reply{Message: l.t("already_queued")}
	}
	return q2spot.Reply{Message: l.t("already_saved")}
}

// anyAvailable is whether Yandex plays any of the chapters.
func anyAvailable(chs []yandex.Track) bool {
	for _, ch := range chs {
		if ch.Available {
			return true
		}
	}
	return false
}

// bookBytesToAdd is about how many bytes the book's chapters that saving it would queue take: those
// Yandex plays that are neither saved as chapters nor queued. A chapter saved as a song counts as
// still to save, as it is not in the book's folder.
func (d *daemon) bookBytesToAdd(b yandex.Book) int64 {
	queued := d.dl.queued()
	var secs int64
	for _, ch := range b.Chapters {
		p, saved := d.saved.path(ch.ID)
		if ch.Available && !(saved && d.saved.isChapter(p)) && !queued[ch.ID] {
			secs += int64(ch.Duration / time.Second)
		}
	}
	return secs * bookBytesPerSecond
}

// savedBooksPage is the app's book folders on the card, each opening its chapters in order, after a
// Select to Delete row that opens the books with a tick on each. It answers from the app's index of
// the card alone, so it answers signed in or not, with or without Wi-Fi.
func (d *daemon) savedBooksPage(l lang, cursor string) q2spot.Reply {
	books := d.saved.savedBooks()
	var rows []q2spot.Row
	if len(books) > 0 {
		rows = append(rows, q2spot.Row{Kind: "list", URI: "pickbooks", Title: l.t("select_delete")})
	}
	for _, b := range books {
		rows = append(rows, q2spot.Row{Kind: "local", URI: filepath.ToSlash(filepath.Join(d.saved.books, b.Dir)) + "/",
			Title: b.Dir, Subtitle: chaptersText(l, len(b.IDs)), Context: "album"})
	}
	if len(rows) == 0 {
		return q2spot.Reply{Rows: []q2spot.Row{{Kind: "info", Title: l.t("saved_books_empty")}}}
	}
	return page(rows, cursor)
}

// chaptersText is "n chapters" in l, in the form the number takes.
func chaptersText(l lang, n int) string { return countText(l, n, "n_chapters") }

// sizeText is a size as the Books pages give it: whole megabytes ("850 MB") below a gigabyte, and
// gigabytes with one decimal from there ("1.5 GB", in Russian "1,5 ГБ").
func sizeText(l lang, bytes int64) string {
	mb := (bytes + 500_000) / 1_000_000
	if mb < 1000 {
		return fmt.Sprintf(l.t("size_mb"), mb)
	}
	gb := strconv.FormatFloat(float64(bytes)/1e9, 'f', 1, 64)
	if l == langRU {
		gb = strings.Replace(gb, ".", ",", 1)
	}
	return fmt.Sprintf(l.t("size_gb"), gb)
}
