package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
)

// The firmware's key for a row's cover: FNV-1a 32 over "<uri>\t<context>", 8 lowercase hex digits.
func TestArtKey(t *testing.T) {
	if got := artKey("tracks", "album:100"); got != "8acf1e56" {
		t.Fatalf("artKey = %s, want 8acf1e56", got)
	}
}

func TestHasCap(t *testing.T) {
	capsFile = filepath.Join(t.TempDir(), "q2-addon.caps")
	t.Cleanup(func() { capsFile = "/tmp/q2-addon.caps" })
	if hasCap("art") {
		t.Fatal("a missing file has art")
	}
	os.WriteFile(capsFile, []byte("pages art goto\n"), 0o644)
	for word, want := range map[string]bool{"art": true, "goto": true, "sections": false, "ar": false, "": false} {
		if hasCap(word) != want {
			t.Errorf("hasCap(%q) = %v", word, !want)
		}
	}
}

// coverOf is row's cover file's bytes, nil when it has none.
func coverOf(r *rig, row []string) []byte {
	b, _ := os.ReadFile(filepath.Join(r.artDir(), artKey(row[1], row[4])+".jpg"))
	return b
}

func isJPEG(b []byte) bool { return len(b) > 2 && b[0] == 0xff && b[1] == 0xd8 }

func coverRequests(f *fakeYandex, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.coverRequests[path]
}

func allCoverRequests(f *fakeYandex) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.coverRequests {
		n += k
	}
	return n
}

func artFiles(r *rig) int {
	es, _ := os.ReadDir(r.artDir())
	return len(es)
}

func storeDir(r *rig) string { return strings.TrimSuffix(r.state, ".state") + ".covers" }

func TestCoversBesideRows(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	r.caps("pages art")
	for _, op := range []string{"albums", "artists", "playlists"} {
		_, _, rows := ask(t, r.sock, op)
		if len(rows) == 0 {
			t.Fatalf("%s: no rows", op)
		}
		if !isJPEG(coverOf(r, rows[0])) {
			t.Errorf("%s: %q has no cover", op, rows[0])
		}
	}
}

func TestCoversNeedArt(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	r.caps("pages sections")
	ask(t, r.sock, "albums")
	ask(t, r.sock, "tracks", "album:100")
	if n := allCoverRequests(f); n != 0 || artFiles(r) != 0 {
		t.Fatalf("%d cover requests, %d files, without art", n, artFiles(r))
	}
}

// An album's songs share its cover: it is fetched once, and each song's row has a file of its own.
func TestCoverFetchedOncePerAddress(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	r.caps("art")
	_, _, rows := ask(t, r.sock, "tracks", "album:100")
	if len(rows) != 5 {
		t.Fatalf("%d rows", len(rows))
	}
	if coverOf(r, rows[0]) != nil || coverOf(r, rows[1]) != nil {
		t.Error("Play All or Download All has a cover")
	}
	for _, row := range rows[2:] {
		if !isJPEG(coverOf(r, row)) {
			t.Errorf("%q has no cover", row)
		}
	}
	if n := coverRequests(f, "/c/100x100"); n != 1 {
		t.Fatalf("the shared cover was asked %d times", n)
	}
}

// A long list's page fetches its own rows' covers, not the whole list's.
func TestCoversOnlyForThePage(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.chartSize, f.distinctCovers = 150, true })
	r := streamRig(t, f)
	r.caps("pages art")
	_, msg, rows := ask(t, r.sock, "tracks", "chart")
	if msg != "pages" || len(rows) >= 150 {
		t.Fatalf("message %q, %d rows", msg, len(rows))
	}
	if n := allCoverRequests(f); n != len(rows)-2 {
		t.Fatalf("%d cover requests for a page of %d songs", n, len(rows)-2)
	}
}

// A slow cover server holds the reply back at most artWait; the cover arrives for next time.
func TestCoverWaitBounded(t *testing.T) {
	artWait = 200 * time.Millisecond
	t.Cleanup(func() { artWait = 4 * time.Second })
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.coverHold = gate })
	r := streamRig(t, f)
	r.caps("art")
	start := time.Now()
	_, _, rows := ask(t, r.sock, "albums")
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the reply took %v", took)
	}
	if coverOf(r, rows[0]) != nil {
		t.Fatal("a cover still being fetched is there")
	}
	close(gate)
	waitFor(t, "the cover fetched", func() bool {
		_, _, rows = ask(t, r.sock, "albums")
		return isJPEG(coverOf(r, rows[0]))
	})
	if n := coverRequests(f, "/al/100/100x100"); n != 1 {
		t.Fatalf("the cover was asked %d times", n)
	}
}

// A cover that fails, or isn't a picture, leaves its row without one; the others have theirs.
func TestCoverFailSkipped(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) {
		f.chartSize, f.distinctCovers = 3, true
		f.coverStatus = map[string]int{"/c/2/100x100": 404}
		f.coverBody = map[string][]byte{"/c/3/100x100": []byte("<html>not a picture</html>")}
	})
	r := streamRig(t, f)
	r.caps("art")
	_, _, rows := ask(t, r.sock, "tracks", "chart")
	if !isJPEG(coverOf(r, rows[2])) || coverOf(r, rows[3]) != nil || coverOf(r, rows[4]) != nil {
		t.Fatalf("covers: %v %v %v", coverOf(r, rows[2]) != nil, coverOf(r, rows[3]) != nil, coverOf(r, rows[4]) != nil)
	}
}

// The covers people give their playlists come as PNGs; the row's file is a JPEG all the same.
func TestPNGCoverBecomesJPEG(t *testing.T) {
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.coverBody = map[string][]byte{"/pl/3/100x100": b.Bytes()} })
	r := streamRig(t, f)
	r.caps("art")
	_, _, rows := ask(t, r.sock, "playlists")
	for _, row := range rows {
		if row[4] == "playlist:7:3" {
			if !isJPEG(coverOf(r, row)) {
				t.Fatalf("the PNG cover's file: %q", coverOf(r, row))
			}
			return
		}
	}
	t.Fatalf("no playlist 7:3 in %q", rows)
}

func TestCoversCleanedAtStart(t *testing.T) {
	var dirs []string
	newRig(t, nil, func(r *rig) {
		dirs = []string{r.artDir(), storeDir(r)}
		for _, d := range dirs {
			os.MkdirAll(d, 0o755)
			os.WriteFile(filepath.Join(d, "old.jpg"), []byte{0xff, 0xd8}, 0o644)
		}
	})
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, "old.jpg")); !os.IsNotExist(err) {
			t.Errorf("%s kept an old cover", d)
		}
	}
}

// Past their limits the oldest covers go, never one the reply being made uses.
func TestCoverLimits(t *testing.T) {
	keepCovers, keepArt = 4, 5
	t.Cleanup(func() { keepCovers, keepArt = 400, 800 })
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) {
		f.chartSize, f.distinctCovers = 4, true
		f.liked, f.disliked = map[string]bool{}, map[string]bool{}
		for n := 5; n <= 8; n++ {
			f.liked[strconv.Itoa(n)] = true
		}
	})
	r := streamRig(t, f)
	r.caps("art")
	ask(t, r.sock, "tracks", "chart")
	_, _, rows := ask(t, r.sock, "tracks", "liked")
	if len(rows) != 6 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, row := range rows[2:] {
		if !isJPEG(coverOf(r, row)) {
			t.Errorf("%q lost its cover", row)
		}
	}
	store, _ := os.ReadDir(storeDir(r))
	if len(store) > 4 || artFiles(r) > 5 {
		t.Fatalf("%d covers kept, %d row files", len(store), artFiles(r))
	}
}

// A cover that failed isn't asked for again at once, and the next opening doesn't wait for it.
func TestFailedCoverNotRetried(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.coverStatus = map[string]int{"/al/100/100x100": 404} })
	r := streamRig(t, f)
	r.caps("art")
	ask(t, r.sock, "albums")
	start := time.Now()
	ask(t, r.sock, "albums")
	if took := time.Since(start); took > time.Second {
		t.Fatalf("the second opening took %v", took)
	}
	if n := coverRequests(f, "/al/100/100x100"); n != 1 {
		t.Fatalf("the failed cover was asked %d times", n)
	}
}

// Covers still waiting for a free download slot when their reply has stopped waiting are dropped,
// so a slow cover server doesn't build a queue that holds up the lists opened after.
func TestQueuedCoversDropped(t *testing.T) {
	artWait = 200 * time.Millisecond
	t.Cleanup(func() { artWait = 4 * time.Second })
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.chartSize, f.distinctCovers, f.coverHold = 10, true, gate })
	r := streamRig(t, f)
	r.caps("art")
	ask(t, r.sock, "tracks", "chart")
	time.Sleep(2 * artWait) // past the reply's wait: the queued covers give up
	close(gate)
	time.Sleep(300 * time.Millisecond)
	if n := allCoverRequests(f); n > artSlots {
		t.Fatalf("%d covers fetched, with %d slots", n, artSlots)
	}
}

// A row's file is never written through another file's link: a reply placing the same row at the
// same moment can't cut a shared cover short (here, a link left where this placing links to).
func TestPlaceNeverWritesThroughALink(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "store.jpg"), filepath.Join(dir, "row.jpg")
	os.WriteFile(src, []byte{0xff, 0xd8, 1, 2, 3}, 0o644)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(src, old, old)
	linkFile = func(from, to string) error {
		os.Link(from, to) // another reply's link got there first
		return os.ErrExist
	}
	t.Cleanup(func() { linkFile = os.Link })
	if err := place(src, dst); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(src); !info.ModTime().Equal(old) {
		t.Fatal("the stored cover was written to")
	}
	if b, _ := os.ReadFile(dst); !isJPEG(b) || len(b) != 5 {
		t.Fatalf("row file %v", b)
	}
}

// partFiles is dir's unfinished files.
func partFiles(dir string) []string {
	ps, _ := filepath.Glob(filepath.Join(dir, "*.part"))
	return ps
}

// A placing or a store write that fails leaves no unfinished file in /tmp, which is the Q2's memory.
func TestFailedWritesLeaveNoParts(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "store.jpg")
	os.WriteFile(src, []byte{0xff, 0xd8}, 0o644)
	blocked := filepath.Join(dir, "row.jpg") // a folder with a file in it: nothing can be renamed over it
	os.MkdirAll(filepath.Join(blocked, "x"), 0o755)
	if place(src, blocked) == nil {
		t.Fatal("placed over a folder")
	}
	if err := writeWhole(blocked, []byte{0xff, 0xd8}); err == nil {
		t.Fatal("written over a folder")
	}
	if ps := partFiles(dir); len(ps) != 0 {
		t.Fatalf("left %v", ps)
	}
}

// A row keeps the cover it shows while its stored copy is fetched again (the store was trimmed).
func TestCoverKeptWhileRefetched(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	r.caps("art")
	_, _, rows := ask(t, r.sock, "albums")
	if !isJPEG(coverOf(r, rows[0])) {
		t.Fatal("no cover")
	}
	os.RemoveAll(storeDir(r))
	os.MkdirAll(storeDir(r), 0o755)
	artWait = 200 * time.Millisecond
	t.Cleanup(func() { artWait = 4 * time.Second })
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.coverHold = gate })
	t.Cleanup(func() { close(gate) })
	_, _, rows = ask(t, r.sock, "albums")
	if !isJPEG(coverOf(r, rows[0])) {
		t.Fatal("the row lost its cover while it was fetched again")
	}
}

// Signing out forgets the account's covers, as it forgets its lists.
func TestSignOutClearsCovers(t *testing.T) {
	r := streamRig(t, nil)
	r.caps("art")
	ask(t, r.sock, "albums")
	if artFiles(r) == 0 {
		t.Fatal("no cover")
	}
	ask(t, r.sock, "signout")
	store, _ := os.ReadDir(storeDir(r))
	if artFiles(r) != 0 || len(store) != 0 {
		t.Fatalf("%d row files and %d covers kept after signing out", artFiles(r), len(store))
	}
}

// Pages asked at the same time for the same rows each leave every row a whole cover.
func TestConcurrentCoversSameRows(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.chartSize, f.distinctCovers = 20, true })
	r := streamRig(t, f)
	r.caps("art")
	done := make(chan [][]string)
	for i := 0; i < 8; i++ {
		go func() { _, _, rows := ask(t, r.sock, "tracks", "chart"); done <- rows }()
	}
	var rows [][]string
	for i := 0; i < 8; i++ {
		rows = <-done
	}
	for _, row := range rows[2:] {
		b := coverOf(r, row)
		if _, err := jpeg.Decode(bytes.NewReader(b)); err != nil {
			t.Errorf("%q: %v", row, err)
		}
	}
	if ps := partFiles(r.artDir()); len(ps) != 0 {
		t.Errorf("left %v", ps)
	}
}

// A cover lost to a Wi-Fi blip is asked for again at the next opening: only a failure that would
// repeat (no such cover, not a picture) is remembered.
func TestNetworkFailedCoverRetried(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.coverDrops = map[string]int{"/al/100/100x100": 1} })
	r := streamRig(t, f)
	r.caps("art")
	_, _, rows := ask(t, r.sock, "albums")
	if coverOf(r, rows[0]) != nil {
		t.Fatal("a dropped cover is there")
	}
	_, _, rows = ask(t, r.sock, "albums")
	if !isJPEG(coverOf(r, rows[0])) {
		t.Fatal("the cover wasn't fetched again once the network was back")
	}
}

// A list with more covers than the store keeps doesn't fetch them again when it is opened again:
// the rows still have their files.
func TestReopenedLongListKeepsCovers(t *testing.T) {
	keepCovers = 60
	t.Cleanup(func() { keepCovers = 400 })
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.chartSize, f.distinctCovers = 150, true })
	r := streamRig(t, f)
	r.caps("pages art")
	_, _, first := ask(t, r.sock, "tracks", "chart")
	at := len(first)
	for i := 0; i < 2; i++ { // two more pages, as Q2 Pod asks them
		_, _, rows := ask(t, r.sock, "tracks", "chart", strconv.Itoa(at))
		at += len(rows)
	}
	before := allCoverRequests(f)
	_, _, again := ask(t, r.sock, "tracks", "chart")
	if n := allCoverRequests(f) - before; n != 0 {
		t.Fatalf("%d covers fetched again on reopening", n)
	}
	if !isJPEG(coverOf(r, again[2])) {
		t.Fatal("the first song lost its cover")
	}
}

// A cover still downloading when the user signs out isn't kept once it arrives.
func TestSignOutStopsCoverFetches(t *testing.T) {
	artWait = 200 * time.Millisecond
	t.Cleanup(func() { artWait = 4 * time.Second })
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.coverHold = gate })
	r := streamRig(t, f)
	r.caps("art")
	ask(t, r.sock, "albums")
	ask(t, r.sock, "signout")
	close(gate)
	time.Sleep(300 * time.Millisecond)
	store, _ := os.ReadDir(storeDir(r))
	if artFiles(r) != 0 || len(store) != 0 {
		t.Fatalf("%d row files and %d covers arrived after signing out", artFiles(r), len(store))
	}
}

// The wait for covers fits in what is left of the reply's time, so a page that was slow to make
// isn't made late by them.
func TestCoverWaitWithinBudget(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.coverHold = gate })
	t.Cleanup(func() { close(gate) })
	r := streamRig(t, f)
	r.caps("art")
	li := listing{rows: []q2spot.Row{{Kind: "list", URI: "tracks", Title: "Album", Context: "album:100"}},
		covers: []string{"avatars.example/al/100/%%"}}
	start := time.Now()
	r.d.coveredPage(li, "", time.Now().Add(100*time.Millisecond))
	if took := time.Since(start); took > time.Second {
		t.Fatalf("waited %v for a cover with 100 ms left", took)
	}
}
