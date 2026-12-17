package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
)

// Songs, albums and playlists can be held to save; Play All, Top Songs and info rows can't.
func TestRowsOfferSave(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unavailable = map[string]bool{"2": true} })
	r := streamRig(t, f)
	_, _, rows := ask(t, r.sock, "tracks", "album:100")
	if shape(rows) != "action play Play All | action save Download All | action play Song 1 | info  Song 2 | action play Song 3" ||
		rows[1][4] != "##album:100" || rows[0][5] != "" || rows[1][5] != "" || rows[3][5] != "" {
		t.Fatalf("%s %q", shape(rows), rows)
	}
	if rows[2][5] != "save" || rows[4][5] != "save" {
		t.Fatalf("song positions %q %q", rows[2][5], rows[4][5])
	}
	_, _, rows = ask(t, r.sock, "playlists")
	for _, row := range rows {
		if row[5] != "save" {
			t.Errorf("playlist row %q", row)
		}
	}
	_, _, rows = ask(t, r.sock, "albums")
	if rows[0][5] != "save" {
		t.Errorf("album row %q", rows[0])
	}
	_, _, rows = ask(t, r.sock, "artist", "3")
	if rows[0][5] != "" || rows[1][5] != "save" { // Top Songs has none; the album does
		t.Errorf("artist rows %q", rows)
	}
}

// A list with no song to save has no Download All.
func TestNoDownloadAllWithoutSongs(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unavailable = map[string]bool{"1": true, "2": true, "3": true} })
	r := streamRig(t, f)
	_, _, rows := ask(t, r.sock, "tracks", "album:100")
	if strings.Contains(shape(rows), "Download All") {
		t.Fatalf("%s", shape(rows))
	}
}

// The mark is put on when the page answers, so a list fetched before a song was saved shows it.
func TestOnCardMark(t *testing.T) {
	r := saveRig(t, nil, nil)
	_, _, before := ask(t, r.sock, "tracks", "album:100") // held now
	if strings.HasPrefix(before[3][3], "On the card") {
		t.Fatalf("marked before saving: %q", before[3])
	}
	ask(t, r.sock, "save", "1#2#album:100")
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	_, _, rows := ask(t, r.sock, "tracks", "album:100")
	if rows[3][3] != "On the card · Artist · Album" || strings.HasPrefix(rows[2][3], "On the card") ||
		strings.HasPrefix(rows[4][3], "On the card") {
		t.Fatalf("subtitles %q %q %q", rows[2][3], rows[3][3], rows[4][3])
	}
	// A song whose file was deleted is no longer marked, and is forgotten.
	p, _ := r.d.saved.path("2")
	os.Remove(p)
	_, _, rows = ask(t, r.sock, "tracks", "album:100")
	if rows[3][3] != "Artist · Album" {
		t.Fatalf("subtitle after delete %q", rows[3][3])
	}
	if _, ok := r.d.saved.path("2"); ok {
		t.Fatal("the deleted song is still indexed")
	}
}

// Saving what is only queued says so; saving what is on the card says it is saved.
func TestSaveAlreadyMessages(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "song 1 under way", func() bool { c, w, _ := r.queueIDs(); return c == "1" && len(w) == 2 })
	for _, arg := range []string{"album:100", "1#2#album:100", "0#1#album:100"} {
		if _, msg, _ := ask(t, r.sock, "save", arg); msg != "Already in the queue" {
			t.Fatalf("%s: %q", arg, msg)
		}
	}
	close(hold)
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	for _, arg := range []string{"album:100", "1#2#album:100"} {
		if _, msg, _ := ask(t, r.sock, "save", arg); msg != "Already saved" {
			t.Fatalf("%s once saved: %q", arg, msg)
		}
	}
}

// A count of songs reads right for one and for many, in both languages.
func TestSongCount(t *testing.T) {
	for n, want := range map[int]string{1: "1 song", 2: "2 songs", 5: "5 songs", 11: "11 songs", 21: "21 songs"} {
		if got := songCount(langEN, n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{1: "1 песня", 2: "2 песни", 4: "4 песни", 5: "5 песен", 11: "11 песен", 12: "12 песен",
		14: "14 песен", 21: "21 песня", 22: "22 песни", 25: "25 песен", 101: "101 песня", 111: "111 песен", 0: "0 песен"} {
		if got := songCount(langRU, n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

func TestMenuSavingRows(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	r := saveRig(t, f, nil)
	_, _, rows := ask(t, r.sock, "menu")
	if shape(rows) != signedInMenu || rows[9][3] != "" {
		t.Fatalf("%s / %q", shape(rows), rows[9][3])
	}
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "a song under way", func() bool { c, _, _ := r.queueIDs(); return c != "" })
	_, _, rows = ask(t, r.sock, "menu")
	if rows[9][3] != "3 songs" {
		t.Fatalf("subtitle %q", rows[9][3])
	}
	close(hold)
}

// holdQueue starts saving album 100 with its downloads held: song 1 is under way, 2 and 3 wait. The
// downloads are let go when the test ends.
func holdQueue(t *testing.T) *rig {
	t.Helper()
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	t.Cleanup(func() { close(hold) })
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "song 1 under way", func() bool { c, w, _ := r.queueIDs(); return c == "1" && len(w) == 2 })
	return r
}

func TestDownloadsPage(t *testing.T) {
	r := holdQueue(t)
	r.d.dl.mu.Lock()
	r.d.dl.done, r.d.dl.total = 250, 1000
	r.d.dl.failed = append(r.d.dl.failed, &item{Track: fakeTrack(4), Err: "Couldn't save it"})
	r.d.dl.mu.Unlock()

	r.caps("progress")
	_, msg, rows := ask(t, r.sock, "downloads")
	// Retry Failed and Clear Queue come right after the song being saved, ahead of the long lists.
	want := "progress  Song 1 | action retryall Retry Failed | action clearqueue Clear Queue | " +
		"action unqueue Song 2 | action unqueue Song 3 | action retry Song 4"
	if msg != "refresh" || shape(rows) != want {
		t.Fatalf("message %q, rows %s", msg, shape(rows))
	}
	if rows[0][3] != "25%25" || rows[0][5] != "250" || rows[0][1] != "" || rows[0][4] != "" {
		t.Fatalf("progress row %q", rows[0])
	}
	if rows[3][4] != "2" || rows[4][4] != "3" || rows[5][4] != "4" || rows[5][3] != "Couldn't save it" {
		t.Fatalf("rows %q", rows)
	}

	// Without the word, the same line is an info row with the percentage and nothing for the Q2 to send.
	r.caps("")
	_, _, rows = ask(t, r.sock, "downloads")
	if rows[0][0] != "info" || rows[0][2] != "Song 1" || rows[0][3] != "25%25" || rows[0][5] != "" {
		t.Fatalf("info row %q", rows[0])
	}
}

func TestDownloadsPageEmpty(t *testing.T) {
	r := saveRig(t, nil, nil)
	_, msg, rows := ask(t, r.sock, "downloads")
	if msg == "refresh" || len(rows) != 1 || rows[0][0] != "info" || rows[0][2] != "Nothing in the queue" ||
		!strings.Contains(rows[0][3], "Hold Play/Pause") {
		t.Fatalf("message %q, rows %q", msg, rows)
	}
}

// A long queue shows its first 40 waiting songs and how many more wait, and what room is left for
// the failed songs and how many more failed: one reply, which fits and keeps refreshing.
func TestDownloadsPageLong(t *testing.T) {
	r := holdQueue(t)
	r.d.dl.mu.Lock()
	for i := 100; i < 400; i++ {
		r.d.dl.waiting = append(r.d.dl.waiting, &item{Track: fakeTrack(i)})
	}
	for i := 500; i < 560; i++ {
		r.d.dl.failed = append(r.d.dl.failed, &item{Track: fakeTrack(i), Err: "Couldn't save it"})
	}
	r.d.dl.mu.Unlock()
	rep := r.d.page(q2spot.Request{Op: "downloads"})
	if _, kept := rep.Encode("0"); kept != len(rep.Rows) {
		t.Fatalf("a reply of %d rows keeps %d", len(rep.Rows), kept)
	}
	if rep.Message != "refresh" || rep.Cursor != "" {
		t.Fatalf("message %q, cursor %q", rep.Message, rep.Cursor)
	}
	var kinds []string
	unqueue, retry := 0, 0
	for _, row := range rep.Rows {
		switch row.URI {
		case "unqueue":
			unqueue++
		case "retry":
			retry++
		default:
			kinds = append(kinds, row.Kind+" "+row.Title)
		}
	}
	// The song under way, Retry Failed, Clear Queue, then 40 of the 302 waiting and the count of
	// the rest, then the failed songs there is room for and the count of the rest.
	want := "info Song 1 | action Retry Failed | action Clear Queue | info 262 more in the queue | info 55 more failed"
	if got := strings.Join(kinds, " | "); got != want || unqueue != 40 || retry != 5 || len(rep.Rows) != q2spot.MaxRows {
		t.Fatalf("rows %s, %d waiting, %d failed", got, unqueue, retry)
	}
	if rep.Rows[3].URI != "unqueue" || rep.Rows[3].Context != "2" || rep.Rows[43].Kind != "info" {
		t.Fatalf("rows %v", rep.Rows)
	}
}

func TestDownloadsPageStalled(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, nil)
	ask(t, r.sock, "tracks", "album:100")
	f.set(func(f *fakeYandex) { f.offline = true })
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "stalled", func() bool { return r.stalled() == "offline" })
	_, _, rows := ask(t, r.sock, "downloads")
	if rows[0][0] != "info" || rows[0][2] != "Can't reach Yandex Music" || !strings.Contains(shape(rows), "action unqueue Song 2") {
		t.Fatalf("%s", shape(rows))
	}
}

func TestSavedPages(t *testing.T) {
	r := saveRig(t, nil, nil)
	_, _, rows := ask(t, r.sock, "saved")
	if len(rows) != 1 || rows[0][0] != "info" || rows[0][2] != "No saved songs yet" {
		t.Fatalf("empty: %q", rows)
	}
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	// A song with no album goes loose into its artist's folder.
	loose := filepath.Join(r.savedRoot(), "Artist", "Single [9].mp3")
	os.WriteFile(loose, []byte("x"), 0o644)
	r.d.saved.scan()

	_, _, rows = ask(t, r.sock, "saved")
	if shape(rows) != "list pick Select to Delete | list saved Artist" || rows[1][4] != "Artist" {
		t.Fatalf("artists: %s %q", shape(rows), rows)
	}
	_, _, rows = ask(t, r.sock, "saved", "Artist")
	albumDir := filepath.ToSlash(filepath.Join(r.savedRoot(), "Artist", "2024 - Album")) + "/"
	if len(rows) != 2 || rows[0][0] != "local" || rows[0][1] != albumDir || rows[0][4] != "album" || rows[0][2] != "2024 - Album" ||
		rows[1][0] != "local" || rows[1][1] != filepath.ToSlash(loose) || rows[1][2] != "Single" || rows[1][4] != "" {
		t.Fatalf("albums: %q", rows)
	}
	// A name that is not a plain folder name shows nothing.
	if _, _, rows = ask(t, r.sock, "saved", ".."); len(rows) != 1 || rows[0][0] != "info" {
		t.Fatalf("..: %q", rows)
	}
}

// A song saved to the card is copied into the session, not downloaded again.
func TestStreamCopiesSavedSong(t *testing.T) {
	r := saveRig(t, nil, nil)
	ask(t, r.sock, "tracks", "album:100")
	ask(t, r.sock, "save", "1#2#album:100")
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	p, _ := r.d.saved.path("2")
	want, _ := os.ReadFile(p)
	r.f.set(func(f *fakeYandex) { f.served = map[string]bool{} })
	if _, msg, _ := ask(t, r.sock, "play", "0#1#album:100"); msg != "Playing" {
		t.Fatalf("play: %q", msg)
	}
	waitFor(t, "three songs", func() bool { return len(r.songs()) == 3 })
	got, err := os.ReadFile(filepath.Join(r.session(), "002 - Song 2 [2].mp3"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("session copy: %d bytes, want %d (%v)", len(got), len(want), err)
	}
	time.Sleep(100 * time.Millisecond)
	if r.f.wasServed("2") || !r.f.wasServed("1") || !r.f.wasServed("3") {
		t.Fatalf("served: 1 %v, 2 %v, 3 %v", r.f.wasServed("1"), r.f.wasServed("2"), r.f.wasServed("3"))
	}
}

// A saved file that is gone is not copied: the song is downloaded as before.
func TestStreamSavedSongGoneIsFetched(t *testing.T) {
	r := saveRig(t, nil, nil)
	ask(t, r.sock, "save", "1#2#album:100")
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	p, _ := r.d.saved.path("2")
	os.Remove(p)
	r.f.set(func(f *fakeYandex) { f.served = map[string]bool{} })
	ask(t, r.sock, "play", "##album:100")
	waitFor(t, "three songs", func() bool { return len(r.songs()) == 3 })
	if !r.f.wasServed("2") {
		t.Fatal("song 2 was not downloaded")
	}
}

// A chapter's row on the Downloads page is titled with the chapter, its book's title below: after
// it the percentage of the one under way, and a failed one's reason.
func TestDownloadsPageShowsChapters(t *testing.T) {
	r := holdQueue(t)
	b := fakeBook(t, r)
	r.d.dl.addChapters(b.Chapters[:2], fakeBookRef)
	failed := &item{Track: b.Chapters[2], Book: &bookRef{ID: "900", Title: "Book", Dir: "Book (Narrator)"}, Err: "Couldn't save it"}
	r.d.dl.mu.Lock()
	r.d.dl.failed = append(r.d.dl.failed, failed)
	r.d.dl.mu.Unlock()
	_, _, rows := ask(t, r.sock, "downloads")
	var titles, subtitles []string
	for _, row := range rows {
		if row[1] == "unqueue" && strings.HasPrefix(row[4], "90") {
			titles, subtitles = append(titles, row[2]), append(subtitles, row[3])
		}
	}
	if strings.Join(titles, ",") != "Part 1,Part 2" || strings.Join(subtitles, ",") != "Book,Book" {
		t.Fatalf("rows %q", rows)
	}
	if row := rowWith(rows, "retry", "903"); row == nil || row[2] != "Part 3" || row[3] != "Book · Couldn't save it" {
		t.Fatalf("failed row %q", row)
	}

	// The chapter under way.
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	t.Cleanup(func() { close(hold) })
	r = saveRig(t, f, nil)
	r.d.dl.addChapters(b.Chapters[:1], fakeBookRef)
	waitFor(t, "chapter 901 under way", func() bool { c, _, _ := r.queueIDs(); return c == "901" })
	_, _, rows = ask(t, r.sock, "downloads")
	if rows[0][2] != "Part 1" || rows[0][3] != "Book · 0%25" {
		t.Fatalf("rows %q", rows)
	}
}
