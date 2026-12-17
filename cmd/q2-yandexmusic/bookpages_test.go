package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// saveFakeBook queues the fake's whole book 900 and waits until its three chapters are on the card.
func saveFakeBook(t *testing.T, r *rig) {
	t.Helper()
	if _, msg, _ := ask(t, r.sock, "savebook", "900"); msg != "Saving 3 chapters" {
		t.Fatalf("message %q", msg)
	}
	waitFor(t, "the book saved", func() bool {
		return r.queueEmpty() && exists(r.chapterFile(1)) && exists(r.chapterFile(2)) && exists(r.chapterFile(3))
	})
}

func TestMenuHasBooks(t *testing.T) {
	r := saveRig(t, nil, nil)
	_, _, rows := ask(t, r.sock, "menu")
	for i, row := range rows {
		if row[0] == "list" && row[1] == "tracks" && row[4] == "chart" {
			if i+1 >= len(rows) || rows[i+1][0] != "list" || rows[i+1][1] != "books" || rows[i+1][2] != "Books" {
				t.Fatalf("after Chart: %s", shape(rows))
			}
			return
		}
	}
	t.Fatalf("no Chart row: %s", shape(rows))
}

func TestBooksPage(t *testing.T) {
	r := saveRig(t, nil, nil)
	r.caps("field")
	_, _, rows := ask(t, r.sock, "books")
	if shape(rows) != "field books Search Books | list book Book" {
		t.Fatalf("rows %s", shape(rows))
	}
	if rows[0][4] != "find" {
		t.Fatalf("field context %q", rows[0][4])
	}
	if rows[1][3] != "Narrator" || rows[1][4] != "900" || rows[1][5] != "savebook" {
		t.Fatalf("book row %q", rows[1])
	}

	// Firmware without field rows gets a line saying search needs a newer Q2 Pod instead.
	r.caps("")
	_, _, rows = ask(t, r.sock, "books")
	if rows[0][0] != "info" || rows[0][2] != "Search Books needs a newer Q2 Pod" || rows[0][1] != "" {
		t.Fatalf("first row %q", rows[0])
	}

	// The music pages still leave out the book and the podcast.
	_, _, rows = ask(t, r.sock, "albums")
	if shape(rows) != "list tracks Album" {
		t.Fatalf("albums %s", shape(rows))
	}
}

func TestBooksFind(t *testing.T) {
	r := saveRig(t, nil, nil)
	r.caps("field")
	status, _, rows := ask(t, r.sock, "books", "find", "book")
	if status != "ok" || shape(rows) != "field books Search Books | list bookfound Found: book | list book Book" {
		t.Fatalf("status %s, rows %s", status, shape(rows))
	}
	if rows[1][4] != "book" {
		t.Fatalf("found context %q", rows[1][4])
	}
	// The page asked again by itself keeps the Found row.
	if _, _, rows = ask(t, r.sock, "books"); len(rows) < 2 || rows[1][1] != "bookfound" {
		t.Fatalf("again %s", shape(rows))
	}

	_, _, rows = ask(t, r.sock, "bookfound", "book")
	if shape(rows) != "list book Book" || rows[0][4] != "900" || rows[0][3] != "Narrator" || rows[0][5] != "savebook" {
		t.Fatalf("found %s %q", shape(rows), rows)
	}
	_, _, rows = ask(t, r.sock, "bookfound", "nothing")
	if shape(rows) != "info  Nothing found" {
		t.Fatalf("nothing %s", shape(rows))
	}
	// Blank text is nothing found at once, with no search sent.
	searches := func() int { r.f.mu.Lock(); defer r.f.mu.Unlock(); return len(r.f.searches) }
	before := searches()
	if _, _, rows = ask(t, r.sock, "bookfound", "  "); shape(rows) != "info  Nothing found" || searches() != before {
		t.Fatalf("blank: %s, searches %d then %d", shape(rows), before, searches())
	}

	// Signing out forgets the search.
	ask(t, r.sock, "signout")
	waitFor(t, "a code", func() bool { return r.stateFile()["qr"] != "" })
	r.f.approve()
	waitFor(t, "signed in again", func() bool { return r.d.authState() == authOK })
	_, _, rows = ask(t, r.sock, "books")
	if shape(rows) != "field books Search Books | list book Book" {
		t.Fatalf("after signing out %s", shape(rows))
	}
}

func TestBookPage(t *testing.T) {
	r := saveRig(t, nil, nil)
	status, _, rows := ask(t, r.sock, "book", "900")
	want := "action savebook Download Book | action savebook Part 1 | action savebook Part 2 | action savebook Part 3"
	if status != "ok" || shape(rows) != want {
		t.Fatalf("status %s, rows %s", status, shape(rows))
	}
	if rows[0][3] != "3 chapters, about 4 MB" || rows[0][4] != "900" {
		t.Fatalf("download row %q", rows[0])
	}
	for i, row := range rows[1:] {
		// A held Play/Pause on a chapter queues it, as a press does.
		if ctx := fmt.Sprintf("900#%d", 901+i); row[4] != ctx || row[3] != "1 min" || row[5] != "savebook" {
			t.Errorf("chapter row %q, want context %s and position savebook", row, ctx)
		}
	}

	// A chapter Yandex won't play is a line saying so, and isn't counted.
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unavailable = map[string]bool{"902": true} })
	r = saveRig(t, f, nil)
	_, _, rows = ask(t, r.sock, "book", "900")
	if shape(rows) != "action savebook Download Book | action savebook Part 1 | info  Part 2 | action savebook Part 3" ||
		rows[2][3] != "Not available" || rows[0][3] != "2 chapters, about 3 MB" {
		t.Fatalf("rows %s %q", shape(rows), rows)
	}

	// A music album is not a book.
	if status, _, _ := ask(t, r.sock, "book", "100"); status != "unavailable" {
		t.Fatalf("album 100: %s", status)
	}

	// An id that names a path answers a failure and touches nothing on the card: it only reaches
	// Yandex, where it is escaped.
	before := cardTree(t, r)
	if status, _, rows := ask(t, r.sock, "book", "../x"); status == "ok" || len(rows) != 0 {
		t.Fatalf("book ../x: %s %s", status, shape(rows))
	}
	if after := cardTree(t, r); after != before {
		t.Fatalf("the card changed:\n%s\nto\n%s", before, after)
	}
}

// cardTree lists every file and folder on the rig's card, leaving out the app's own folder, whose
// status and cache files change on their own.
func cardTree(t *testing.T, r *rig) string {
	t.Helper()
	card := filepath.Dir(r.dir)
	var out []string
	filepath.WalkDir(card, func(p string, e os.DirEntry, err error) error {
		if p == r.dir {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(card, p)
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return strings.Join(out, "\n")
}

// A chapter saved as a song, under Yandex Music, is not one of the book's chapters on the card: its
// row on the book's page doesn't point into Yandex Music, and Download Book counts it as still to save.
func TestBookChapterSavedAsSong(t *testing.T) {
	r := saveRig(t, nil, nil)
	for n := 1; n <= 3; n++ {
		p := filepath.Join(r.savedRoot(), "Narrator", "Book", fmt.Sprintf("%02d - Part %d [%d].mp3", n, n, 900+n))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("a song"), 0o644); err != nil {
			t.Fatal(err)
		}
		r.d.saved.add(fmt.Sprint(900+n), p)
	}
	_, _, rows := ask(t, r.sock, "book", "900")
	if shape(rows) != "action savebook Download Book | action savebook Part 1 | action savebook Part 2 | action savebook Part 3" {
		t.Fatalf("rows %s", shape(rows))
	}
	r.free.Store(minFree + 1<<20) // the book's chapters need about 4 MB more than the queue's floor
	if status, msg, _ := ask(t, r.sock, "savebook", "900"); status != "unavailable" || msg != "Not enough room: about 4 MB needed" {
		t.Fatalf("status %s, message %q", status, msg)
	}
}

// With the card lent to USB storage a book isn't queued, and gets no folder name: the folders on
// the card can't be seen, so the user's own could be taken for free.
func TestSaveBookCardAway(t *testing.T) {
	r := saveRig(t, nil, nil)
	r.away.Store(true)
	for _, arg := range []string{"900", "900#901"} {
		if status, msg, _ := ask(t, r.sock, "savebook", arg); status != "unavailable" || msg != "The card is in use" {
			t.Fatalf("savebook %s: status %s, message %q", arg, status, msg)
		}
	}
	if !r.queueEmpty() {
		t.Fatal("something was queued")
	}
	r.d.saved.mu.Lock()
	dir, shelved := r.d.saved.shelf["900"]
	r.d.saved.mu.Unlock()
	if shelved {
		t.Fatalf("the book was given the folder %q", dir)
	}
}

// The book search stops after searchMax/10 pages even when every page holds a book and the total
// says more are coming.
func TestBooksFindStops(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.endlessBooks = true })
	r := saveRig(t, f, nil)
	if _, _, rows := ask(t, r.sock, "bookfound", "book"); len(rows) == 0 || rows[0][1] != "book" {
		t.Fatalf("found %s", shape(rows))
	}
	f.mu.Lock()
	n := 0
	for _, s := range f.searches {
		if strings.HasSuffix(s, "|podcast") {
			n++
		}
	}
	f.mu.Unlock()
	if n > searchMax/10 {
		t.Fatalf("%d book searches sent, want at most %d", n, searchMax/10)
	}
}

func TestSaveBook(t *testing.T) {
	r := saveRig(t, nil, nil)
	saveFakeBook(t, r)
	if fi, err := os.Stat(filepath.Join(r.booksRoot(), "Book (Narrator)")); err != nil || !fi.IsDir() {
		t.Fatalf("book folder: %v", err)
	}
	_, _, rows := ask(t, r.sock, "book", "900")
	if len(rows) != 4 {
		t.Fatalf("rows %s", shape(rows))
	}
	for i, row := range rows[1:] {
		if row[0] != "local" || row[1] != filepath.ToSlash(r.chapterFile(i+1)) || row[4] != "album" || row[3] != "On the card" {
			t.Errorf("chapter row %q", row)
		}
	}
	_, _, rows = ask(t, r.sock, "books")
	if shape(rows) != "info  Search Books needs a newer Q2 Pod | list savedbooks Saved Books | list book Book" {
		t.Fatalf("books %s", shape(rows))
	}
	if rows[2][3] != "Narrator · 3 of 3 on the card" {
		t.Fatalf("book subtitle %q", rows[2][3])
	}
	if _, msg, _ := ask(t, r.sock, "savebook", "900"); msg != "Already saved" {
		t.Fatalf("again: %q", msg)
	}
}

func TestSaveOneChapter(t *testing.T) {
	r := saveRig(t, nil, nil)
	if _, msg, _ := ask(t, r.sock, "savebook", "900#902"); msg != "Saving 1 chapter" {
		t.Fatalf("message %q", msg)
	}
	waitFor(t, "chapter 2 saved", func() bool { return r.queueEmpty() && exists(r.chapterFile(2)) })
	if exists(r.chapterFile(1)) || exists(r.chapterFile(3)) {
		t.Fatal("another chapter was saved")
	}
	if status, _, _ := ask(t, r.sock, "savebook", "900#999"); status != "unavailable" {
		t.Fatalf("unknown chapter: %s", status)
	}
}

// A book none of whose chapters Yandex plays can't be saved, and says so.
func TestSaveBookNoneAvailable(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unavailable = map[string]bool{"901": true, "902": true, "903": true} })
	r := saveRig(t, f, nil)
	status, msg, _ := ask(t, r.sock, "savebook", "900")
	if status != "unavailable" || msg != "Not available" {
		t.Fatalf("status %s, message %q", status, msg)
	}
	if !r.queueEmpty() {
		t.Fatal("something was queued")
	}
}

// A book with no narrator shows how much is on the card alone, with no separator in front.
func TestBookRowNoNarrator(t *testing.T) {
	r := saveRig(t, nil, nil)
	saveFakeBook(t, r)
	li := r.d.bookRows(langEN, []yandex.Album{{ID: "900", Title: "Book", Count: 3}})
	if li.rows[0].Subtitle != "3 of 3 on the card" {
		t.Fatalf("subtitle %q", li.rows[0].Subtitle)
	}
}

func TestSaveBookNeedsRoom(t *testing.T) {
	r := saveRig(t, nil, nil)
	r.free.Store(minFree + 1<<20) // the book needs about 4.3 MB more than the queue's floor
	status, msg, _ := ask(t, r.sock, "savebook", "900")
	if status != "unavailable" || msg != "Not enough room: about 4 MB needed" {
		t.Fatalf("status %s, message %q", status, msg)
	}
	if !r.queueEmpty() {
		t.Fatal("something was queued")
	}
	// One chapter isn't checked: the queue's own floor covers it.
	if _, msg, _ := ask(t, r.sock, "savebook", "900#901"); msg != "Saving 1 chapter" {
		t.Fatalf("one chapter: %q", msg)
	}
}

func TestSaveBookHeldQueue(t *testing.T) {
	r := holdQueue(t)
	if _, msg, _ := ask(t, r.sock, "savebook", "900"); msg != "Saving 3 chapters" {
		t.Fatalf("message %q", msg)
	}
	_, _, rows := ask(t, r.sock, "book", "900")
	if shape(rows) != "action savebook Download Book | info  Part 1 | info  Part 2 | info  Part 3" {
		t.Fatalf("rows %s", shape(rows))
	}
	for _, row := range rows[1:] {
		if row[3] != "In the queue" {
			t.Errorf("chapter row %q", row)
		}
	}
	if _, msg, _ := ask(t, r.sock, "savebook", "900"); msg != "Already in the queue" {
		t.Fatalf("again: %q", msg)
	}
}

func TestSavedBooksPage(t *testing.T) {
	r := saveRig(t, nil, nil)
	// Nothing saved: a line saying so. The menus' own tests show no Saved Books row then.
	if _, _, rows := ask(t, r.sock, "savedbooks"); shape(rows) != "info  No saved books yet" {
		t.Fatalf("empty %s", shape(rows))
	}

	saveFakeBook(t, r)
	own := filepath.Join(r.booksRoot(), "Mine", "01.mp3") // the user's own book, never listed
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("own"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, rows := ask(t, r.sock, "savedbooks")
	if shape(rows) != "list pickbooks Select to Delete | local "+filepath.ToSlash(filepath.Join(r.booksRoot(), "Book (Narrator)"))+"/ Book (Narrator)" ||
		rows[1][4] != "album" || rows[1][3] != "3 chapters" {
		t.Fatalf("rows %s %q", shape(rows), rows)
	}

	// Signed out, the menu still offers the books on the card, and the page still answers.
	ask(t, r.sock, "signout")
	_, _, menu := ask(t, r.sock, "menu")
	if !strings.Contains(shape(menu), "list savedbooks Saved Books | action language") {
		t.Fatalf("menu %s", shape(menu))
	}
	if _, _, again := ask(t, r.sock, "savedbooks"); shape(again) != shape(rows) {
		t.Fatalf("signed out %s", shape(again))
	}
	// An argument the page doesn't take changes nothing.
	for _, junk := range []string{"x", "../x"} {
		if _, _, again := ask(t, r.sock, "savedbooks", junk); shape(again) != shape(rows) {
			t.Fatalf("savedbooks %s: %s", junk, shape(again))
		}
	}
}

// Where Yandex Music isn't available, the menu still offers the books on the card.
func TestSavedBooksInRegionMenu(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.serviceAvailable = false })
	r := newRig(t, f, func(r *rig) {
		withToken(fakeToken)(r)
		p := r.chapterFile(1)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("a chapter"), 0o644)
	})
	waitFor(t, "region", func() bool { return r.d.authState() == authRegion })
	_, _, rows := ask(t, r.sock, "menu")
	want := "info  Yandex Music isn't available here | action signout Sign Out | list savedbooks Saved Books | action language Language: English | action stop Stop Yandex Music"
	if shape(rows) != want {
		t.Fatalf("rows %s", shape(rows))
	}
}

func TestBooksPageOffline(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, nil)
	saveFakeBook(t, r)
	r.caps("field")
	r.d.lists.clear()
	f.set(func(f *fakeYandex) { f.offline = true })
	_, _, rows := ask(t, r.sock, "books")
	if shape(rows) != "field books Search Books | list savedbooks Saved Books | info  Can't reach Yandex Music" {
		t.Fatalf("rows %s", shape(rows))
	}
}

func TestBookCapsListed(t *testing.T) {
	r := newRig(t, nil, nil)
	_, _, rows := ask(t, r.sock, "caps")
	ops := map[string]bool{}
	for _, row := range rows {
		ops[row[1]] = true
	}
	for _, op := range []string{"books", "book", "bookfound", "savebook", "savedbooks", "pickbooks", "tickbook"} {
		if !ops[op] {
			t.Errorf("caps has no %s", op)
		}
	}
}

// A long list of books is windowed: the rows at the top come on the first window only, and the
// next window's cursor counts the books alone, so it starts with the first book not yet shown.
func TestBooksPageWindows(t *testing.T) {
	r := saveRig(t, nil, nil)
	r.caps("field")
	var bs []yandex.Album
	for i := range 80 {
		bs = append(bs, yandex.Album{ID: fmt.Sprint(1000 + i), Title: fmt.Sprintf("Book %d", i), Artist: "Narrator", Count: 3})
	}
	r.d.lists.get("books", func() (listing, error) { return listing{books: bs}, nil })
	first := r.d.booksPage(langEN, "", time.Time{})
	if first.Cursor == "" || first.Rows[0].Kind != "field" || first.Rows[1].Title != "Book 0" {
		t.Fatalf("first window: cursor %q, rows %d", first.Cursor, len(first.Rows))
	}
	shown := len(first.Rows) - 1 // the books on the first window
	if first.Cursor != fmt.Sprint(shown) {
		t.Fatalf("cursor %s after %d books", first.Cursor, shown)
	}
	next := r.d.booksPage(langEN, first.Cursor, time.Time{})
	if len(next.Rows) == 0 || next.Rows[0].Title != fmt.Sprintf("Book %d", shown) || next.Rows[0].Kind != "list" {
		t.Fatalf("next window starts with %+v", next.Rows)
	}
}

func TestBookTexts(t *testing.T) {
	for _, c := range []struct {
		l    lang
		n    int
		want string
	}{{langEN, 1, "1 chapter"}, {langEN, 2, "2 chapters"}, {langRU, 1, "1 глава"}, {langRU, 3, "3 главы"},
		{langRU, 11, "11 глав"}, {langRU, 21, "21 глава"}} {
		if got := chaptersText(c.l, c.n); got != c.want {
			t.Errorf("chaptersText(%d, %d) = %q, want %q", c.l, c.n, got, c.want)
		}
	}
	for _, c := range []struct {
		l     lang
		bytes int64
		want  string
	}{{langEN, 4_320_000, "4 MB"}, {langRU, 850_000_000, "850 МБ"}, {langEN, 1_468_800_000, "1.5 GB"},
		{langRU, 1_468_800_000, "1,5 ГБ"}, {langEN, 999_600_000, "1.0 GB"}} {
		if got := sizeText(c.l, c.bytes); got != c.want {
			t.Errorf("sizeText(%d, %d) = %q, want %q", c.l, c.bytes, got, c.want)
		}
	}
}
