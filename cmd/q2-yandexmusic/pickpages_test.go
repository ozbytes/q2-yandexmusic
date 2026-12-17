package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pickRig is the app with an album of three songs (ids 1, 2, 3) and one loose song (id 9) saved
// under "Artist".
func pickRig(t *testing.T) *rig {
	t.Helper()
	r := saveRig(t, nil, nil)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	os.WriteFile(filepath.Join(r.savedRoot(), "Artist", "Single [9].mp3"), []byte("x"), 0o644)
	r.d.saved.scan()
	return r
}

const pickAlbum = "Artist/2024 - Album"

// rowWith is the first row whose uri and context are these; nil when there is none.
func rowWith(rows [][]string, uri, context string) []string {
	for _, row := range rows {
		if row[1] == uri && row[4] == context {
			return row
		}
	}
	return nil
}

func TestSelectRowOnSavedSongs(t *testing.T) {
	r := saveRig(t, nil, nil)
	if _, _, rows := ask(t, r.sock, "saved"); rowWith(rows, "pick", "") != nil {
		t.Fatalf("Select to Delete with nothing saved: %q", rows)
	}
	r = pickRig(t)
	_, _, rows := ask(t, r.sock, "saved")
	if shape(rows) != "list pick Select to Delete | list saved Artist" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestPickPages(t *testing.T) {
	r := pickRig(t)
	_, _, rows := ask(t, r.sock, "pick")
	if shape(rows) != "list pick Artist" || rows[0][4] != "Artist" {
		t.Fatalf("artists: %q", rows)
	}
	_, _, rows = ask(t, r.sock, "pick", "Artist")
	if shape(rows) != "action tickall Select All | list pick 2024 - Album | action tick Single" ||
		rows[0][4] != "Artist" || rows[1][4] != pickAlbum || rows[2][4] != "9" || rows[2][3] != "" {
		t.Fatalf("artist without switch rows: %q", rows)
	}
	r.caps("pages switch")
	_, _, rows = ask(t, r.sock, "pick", "Artist")
	if rows[2][0] != "switch" || rows[2][1] != "tick" || rows[2][3] != "off" {
		t.Fatalf("loose song with switch rows: %q", rows[2])
	}
	_, _, rows = ask(t, r.sock, "pick", pickAlbum)
	if shape(rows) != "action tickall Select All | switch tick 01 - Song 1 | switch tick 02 - Song 2 | switch tick 03 - Song 3" ||
		rows[0][4] != pickAlbum || rows[1][4] != "1" || rows[1][3] != "off" {
		t.Fatalf("album: %q", rows)
	}
}

func TestTickAndCounts(t *testing.T) {
	r := pickRig(t)
	r.caps("switch")
	if status, msg, _ := ask(t, r.sock, "tick", "2"); status != "ok" || msg != "" {
		t.Fatalf("tick: %s %q (a message would delay the tick moving)", status, msg)
	}
	_, _, rows := ask(t, r.sock, "pick", pickAlbum)
	if shape(rows[:2]) != "list todelete Delete Selected (1 song) | action unpick Clear Selection" {
		t.Fatalf("album header: %s", shape(rows))
	}
	if row := rowWith(rows, "tick", "2"); row == nil || row[3] != "on" {
		t.Fatalf("the ticked song: %q", rows)
	}
	if row := rowWith(rows, "tick", "1"); row == nil || row[3] != "off" {
		t.Fatalf("a song not ticked: %q", rows)
	}
	_, _, rows = ask(t, r.sock, "pick", "Artist")
	if row := rowWith(rows, "pick", pickAlbum); row == nil || row[3] != "1 song" || rows[0][1] != "todelete" {
		t.Fatalf("artist page: %q", rows)
	}
	_, _, rows = ask(t, r.sock, "pick")
	if row := rowWith(rows, "pick", "Artist"); row == nil || row[3] != "1 song" || rows[0][1] != "todelete" {
		t.Fatalf("first page: %q", rows)
	}
	ask(t, r.sock, "tick", "2")
	_, _, rows = ask(t, r.sock, "pick", pickAlbum)
	if rowWith(rows, "todelete", "") != nil || rowWith(rows, "tick", "2")[3] != "off" {
		t.Fatalf("after ticking again: %q", rows)
	}
	// Without switch rows a picked song says so in words.
	r.caps("")
	ask(t, r.sock, "tick", "2")
	_, _, rows = ask(t, r.sock, "pick", pickAlbum)
	if row := rowWith(rows, "tick", "2"); row[0] != "action" || row[3] != "Selected" {
		t.Fatalf("picked without switch rows: %q", row)
	}
}

func TestTickAll(t *testing.T) {
	r := pickRig(t)
	r.caps("switch")
	ask(t, r.sock, "tickall", pickAlbum)
	_, _, rows := ask(t, r.sock, "pick", pickAlbum)
	if rows[0][2] != "Delete Selected (3 songs)" || rowWith(rows, "tickall", pickAlbum)[2] != "Clear All" || r.d.picks.count() != 3 {
		t.Fatalf("album picked: %q", rows)
	}
	ask(t, r.sock, "tickall", pickAlbum)
	if r.d.picks.count() != 0 {
		t.Fatalf("%d still picked after Clear All", r.d.picks.count())
	}
	ask(t, r.sock, "tickall", "Artist")
	if r.d.picks.count() != 4 {
		t.Fatalf("the artist's 4 songs: %d picked", r.d.picks.count())
	}
	ask(t, r.sock, "unpick")
	if r.d.picks.count() != 0 {
		t.Fatal("Clear Selection left songs picked")
	}
}

// A request can pick only the app's saved songs, and lists nothing outside the saved folder.
func TestPickRejectsOtherNames(t *testing.T) {
	r := pickRig(t)
	os.WriteFile(filepath.Join(filepath.Dir(r.savedRoot()), "x [5].mp3"), []byte("x"), 0o644)
	for _, req := range [][]string{{"tick", "99"}, {"tick", "../x"}, {"tick", "5"}, {"tick", ""}, {"tickall", ".."}, {"tickall", "/"},
		{"tickall", "Artist/.."}, {"tickall", "../Artist"}, {"tickall", ""}} {
		ask(t, r.sock, req[0], req[1:]...)
	}
	if n := r.d.picks.count(); n != 0 {
		t.Fatalf("%d picked: %v", n, r.d.picks.list())
	}
	for _, where := range []string{"../..", "..", "Artist/..", "/"} {
		_, _, rows := ask(t, r.sock, "pick", where)
		for _, row := range rows {
			if row[1] == "tick" || (row[1] == "pick" && strings.Contains(row[4], "..")) {
				t.Errorf("pick %q lists %q", where, row)
			}
		}
	}
}

// Picks left untouched are forgotten, so a press much later deletes nothing.
func TestSelectionExpires(t *testing.T) {
	pickKeep = 50 * time.Millisecond
	t.Cleanup(func() { pickKeep = 10 * time.Minute })
	r := pickRig(t)
	ask(t, r.sock, "tick", "1")
	time.Sleep(120 * time.Millisecond)
	if n := r.d.picks.count(); n != 0 {
		t.Fatalf("%d still picked", n)
	}
	if _, _, rows := ask(t, r.sock, "pick"); rowWith(rows, "todelete", "") != nil {
		t.Fatalf("Delete Selected after the selection expired: %q", rows)
	}
	if _, msg, _ := ask(t, r.sock, "deletepicked"); msg != "Nothing is selected" {
		t.Fatalf("deletepicked: %q", msg)
	}
	if !r.isSaved("1") {
		t.Fatal("a song was deleted")
	}
}

func TestToDeletePage(t *testing.T) {
	r := pickRig(t)
	if _, _, rows := ask(t, r.sock, "todelete"); shape(rows) != "info  Nothing is selected" {
		t.Fatalf("empty: %s", shape(rows))
	}
	ask(t, r.sock, "tickall", pickAlbum)
	_, _, rows := ask(t, r.sock, "todelete")
	if shape(rows) != "info  Delete 3 songs from the card? | action deletepicked Delete | info  Press Return to cancel" ||
		!strings.Contains(rows[0][3], "2024 - Album") {
		t.Fatalf("%q", rows)
	}
}

func TestSignOutClearsSelection(t *testing.T) {
	r := pickRig(t)
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "signout")
	if r.d.picks.count() != 0 {
		t.Fatal("the selection outlived signing out")
	}
}

func TestDeletePicked(t *testing.T) {
	r := pickRig(t)
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "tick", "2")
	if _, msg, _ := ask(t, r.sock, "deletepicked"); msg != "Deleting 2 songs" {
		t.Fatalf("deletepicked: %q", msg)
	}
	if r.d.picks.count() != 0 {
		t.Fatal("the selection wasn't emptied at once")
	}
	album := filepath.Join(r.savedRoot(), "Artist", "2024 - Album")
	waitFor(t, "the two songs gone", func() bool {
		return !exists(filepath.Join(album, "01 - Song 1 [1].mp3")) && !exists(filepath.Join(album, "02 - Song 2 [2].mp3"))
	})
	if !exists(filepath.Join(album, "03 - Song 3 [3].mp3")) || r.isSaved("1") || r.isSaved("2") || !r.isSaved("3") {
		t.Fatal("the wrong songs were deleted")
	}
	_, _, rows := ask(t, r.sock, "tracks", "album:100")
	if strings.HasPrefix(rows[2][3], "On the card") || !strings.HasPrefix(rows[4][3], "On the card") {
		t.Fatalf("marks after deleting: %q / %q", rows[2][3], rows[4][3])
	}
}

func TestDeleteAllOfArtist(t *testing.T) {
	r := pickRig(t)
	ask(t, r.sock, "tickall", "Artist")
	ask(t, r.sock, "deletepicked")
	waitFor(t, "the artist's folder gone", func() bool { return !exists(filepath.Join(r.savedRoot(), "Artist")) })
	if _, _, rows := ask(t, r.sock, "saved"); len(rows) != 1 || rows[0][0] != "info" {
		t.Fatalf("Saved Songs after deleting everything: %q", rows)
	}
	if !exists(r.savedRoot()) {
		t.Fatal("the saved folder itself was removed")
	}
}

// A second press of Delete, with the first still at work, deletes nothing more and says so.
func TestDeleteTwice(t *testing.T) {
	r := pickRig(t)
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "deletepicked")
	if _, msg, _ := ask(t, r.sock, "deletepicked"); msg != "Nothing is selected" {
		t.Fatalf("second deletepicked: %q", msg)
	}
	waitFor(t, "song 1 gone", func() bool { return !r.isSaved("1") })
	if !r.isSaved("2") || !r.isSaved("3") || !r.isSaved("9") {
		t.Fatal("more than the picked song was deleted")
	}
}

// writeFile writes a file and the folders it needs, failing the test when it can't.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPickBooksPage(t *testing.T) {
	r := saveRig(t, nil, nil)
	r.caps("switch")
	saveFakeBook(t, r)
	writeFile(t, filepath.Join(r.booksRoot(), "Other", "001 - One [801].mp3"), "x")
	writeFile(t, filepath.Join(r.booksRoot(), "Mine", "01.mp3"), "the user's own")
	r.d.saved.scan()

	_, _, rows := ask(t, r.sock, "pickbooks")
	if shape(rows) != "switch tickbook "+fakeBookRef.Dir+" | switch tickbook Other" ||
		rows[0][4] != fakeBookRef.Dir || rows[0][3] != "off" || rows[1][4] != "Other" || rows[1][3] != "off" {
		t.Fatalf("books: %q", rows)
	}
	if status, msg, _ := ask(t, r.sock, "tickbook", fakeBookRef.Dir); status != "ok" || msg != "" {
		t.Fatalf("tickbook: %s %q", status, msg)
	}
	_, _, rows = ask(t, r.sock, "pickbooks")
	if shape(rows[:2]) != "list todelete Delete Selected (3 chapters) | action unpick Clear Selection" {
		t.Fatalf("after ticking: %s", shape(rows))
	}
	if row := rowWith(rows, "tickbook", fakeBookRef.Dir); row == nil || row[3] != "on" {
		t.Fatalf("the ticked book: %q", rows)
	}
	if row := rowWith(rows, "tickbook", "Other"); row == nil || row[3] != "off" {
		t.Fatalf("the book not ticked: %q", rows)
	}
	_, _, rows = ask(t, r.sock, "pick")
	if rows[0][1] != "todelete" || rows[2][1] != "pickbooks" || rows[2][3] != "3 chapters" {
		t.Fatalf("pick with a book ticked: %q", rows)
	}
	ask(t, r.sock, "tickbook", fakeBookRef.Dir)
	_, _, rows = ask(t, r.sock, "pickbooks")
	if rowWith(rows, "todelete", "") != nil || rowWith(rows, "unpick", "") != nil || rowWith(rows, "tickbook", fakeBookRef.Dir)[3] != "off" {
		t.Fatalf("after ticking again: %q", rows)
	}
	if r.d.picks.count() != 0 {
		t.Fatalf("%d still picked", r.d.picks.count())
	}

	_, _, rows = ask(t, r.sock, "savedbooks")
	if shape(rows[:1]) != "list pickbooks Select to Delete" || len(rows) != 3 {
		t.Fatalf("savedbooks: %s", shape(rows))
	}
	_, _, rows = ask(t, r.sock, "pick")
	if shape(rows) != "list pickbooks Books" || rows[0][3] != "" {
		t.Fatalf("pick: %q", rows)
	}

	// Without switch rows a ticked book says so in words.
	r.caps("")
	ask(t, r.sock, "tickbook", "Other")
	_, _, rows = ask(t, r.sock, "pickbooks")
	if row := rowWith(rows, "tickbook", "Other"); row == nil || row[0] != "action" || row[3] != "Selected" {
		t.Fatalf("ticked without switch rows: %q", rows)
	}
}

// With no book saved, the page says there is none, and neither Saved Books nor the select page
// offers it.
func TestPickBooksEmpty(t *testing.T) {
	r := pickRig(t)
	if _, _, rows := ask(t, r.sock, "pickbooks"); shape(rows) != "info  No saved books yet" {
		t.Fatalf("pickbooks: %s", shape(rows))
	}
	if _, _, rows := ask(t, r.sock, "pick"); rowWith(rows, "pickbooks", "") != nil {
		t.Fatalf("pick: %s", shape(rows))
	}
}

// A request can tick only a book folder that holds the app's chapters.
func TestTickBookRejectsOtherNames(t *testing.T) {
	r := pickRig(t)
	saveFakeBook(t, r)
	writeFile(t, filepath.Join(r.booksRoot(), "Mine", "01.mp3"), "the user's own")
	r.d.saved.scan()
	for _, name := range []string{"..", ".", "a/b", `a\b`, "", "Mine", "Artist", fakeBookRef.Dir + "/..", "../Audiobooks/" + fakeBookRef.Dir} {
		ask(t, r.sock, "tickbook", name)
		if n := r.d.picks.count(); n != 0 {
			t.Fatalf("tickbook %q picked %d: %v", name, n, r.d.picks.list())
		}
	}
}

// Ticking a book and deleting it removes its chapters alone: the user's files in its folder, the
// folder they keep, and the Audiobooks folder stay.
func TestTickBookOnlyAppsOwn(t *testing.T) {
	r := saveRig(t, nil, nil)
	saveFakeBook(t, r)
	folder := filepath.Join(r.booksRoot(), fakeBookRef.Dir)
	extra, named := filepath.Join(folder, "extra.mp3"), filepath.Join(folder, "Title [abc].mp3")
	writeFile(t, extra, "the user's own")
	writeFile(t, named, "the user's own too")
	r.d.saved.scan()
	ask(t, r.sock, "tickbook", fakeBookRef.Dir)
	if r.d.picks.count() != 3 {
		t.Fatalf("picked %v", r.d.picks.list())
	}
	if _, msg, _ := ask(t, r.sock, "deletepicked"); msg != "Deleting 3 chapters" {
		t.Fatalf("deletepicked: %q", msg)
	}
	waitFor(t, "the chapters gone", func() bool {
		return !exists(r.chapterFile(1)) && !exists(r.chapterFile(2)) && !exists(r.chapterFile(3))
	})
	for _, p := range []string{extra, named} {
		if b, err := os.ReadFile(p); err != nil || !strings.HasPrefix(string(b), "the user's own") {
			t.Errorf("%s: %q, %v", p, b, err)
		}
	}
	if fi, err := os.Stat(r.booksRoot()); err != nil || !fi.IsDir() {
		t.Fatalf("the Audiobooks folder went: %v", err)
	}
}

func TestDeleteMixedCounts(t *testing.T) {
	r := pickRig(t)
	saveFakeBook(t, r)
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "tick", "2")
	ask(t, r.sock, "tickbook", fakeBookRef.Dir)
	_, _, rows := ask(t, r.sock, "pick")
	if rows[0][2] != "Delete Selected (2 songs, 3 chapters)" {
		t.Fatalf("pick: %q", rows)
	}
	if row := rowWith(rows, "pick", "Artist"); row == nil || row[3] != "2 songs" {
		t.Fatalf("the artist's row: %q", rows)
	}
	_, _, rows = ask(t, r.sock, "todelete")
	if rows[0][2] != "Delete 2 songs, 3 chapters from the card?" || !strings.Contains(rows[0][3], fakeBookRef.Dir) ||
		!strings.Contains(rows[0][3], "2024 - Album") {
		t.Fatalf("todelete: %q", rows[0])
	}
	if _, msg, _ := ask(t, r.sock, "deletepicked"); msg != "Deleting 2 songs, 3 chapters" {
		t.Fatalf("deletepicked: %q", msg)
	}
	waitFor(t, "the songs and the book gone", func() bool {
		return !r.isSaved("1") && !r.isSaved("2") && !exists(filepath.Join(r.booksRoot(), fakeBookRef.Dir))
	})
	if !r.isSaved("3") || !r.isSaved("9") {
		t.Fatal("more than the picked songs were deleted")
	}
}

// The counts in Russian take the forms their numbers need.
func TestPickedTextRussian(t *testing.T) {
	r := pickRig(t)
	saveFakeBook(t, r)
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "tickbook", fakeBookRef.Dir)
	if got := r.d.pickedText(langRU, r.d.picks.list()); got != "1 песня, 3 главы" {
		t.Fatalf("%q", got)
	}
	if got := r.d.pickedText(langRU, nil); got != "" {
		t.Fatalf("none: %q", got)
	}
}
