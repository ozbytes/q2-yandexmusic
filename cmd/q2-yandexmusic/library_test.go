package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// libRig is a signed-in app ready to save songs, whose library request is looked at often. caps
// are Q2 Pod's capability words ("" for none); prep runs before the start, as newRig's does.
func libRig(t *testing.T, f *fakeYandex, caps string, prep ...func(r *rig)) *rig {
	t.Helper()
	libraryPoll = 50 * time.Millisecond
	t.Cleanup(func() { libraryPoll = 2 * time.Second })
	return saveRig(t, f, func(r *rig) {
		if caps != "" {
			r.caps(caps)
		}
		for _, p := range prep {
			p(r)
		}
	})
}

// playlistDir is the Q2's playlist folder beside the app's own: /mnt/mmc/_explaylist_data.
func (r *rig) playlistDir() string { return filepath.Join(filepath.Dir(r.dir), "_explaylist_data") }

func (r *rig) playlist(name string) string { return filepath.Join(r.playlistDir(), name+".m3u") }

func (r *rig) libraryRequest() string { return strings.TrimSuffix(r.state, ".state") + ".library" }

// answerLibrary writes Q2 Pod's answer to the library request, as the firmware does.
func (r *rig) answerLibrary(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(r.libraryRequest()+".done", []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readFile is a file's text, "" while it isn't there. On Windows a file just renamed into place
// can briefly refuse to open ("used by another process"), so a failed read is tried again.
func readFile(path string) string {
	for try := 0; ; try++ {
		b, err := os.ReadFile(path)
		if err == nil || os.IsNotExist(err) || try == 20 {
			return string(b)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// requestLines is the library request's lines, nil while there is none.
func (r *rig) requestLines() []string {
	s := readFile(r.libraryRequest())
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// owned is playlists.json: the playlist names the app has imported, by key.
func (r *rig) owned() map[string]string {
	m := map[string]string{}
	json.Unmarshal([]byte(readFile(filepath.Join(r.dir, "playlists.json"))), &m)
	return m
}

// lines are the paths a playlist file should hold, one a line.
func lines(paths ...string) string { return strings.Join(paths, "\n") + "\n" }

// downloadsTitles are the Downloads page's rows' titles.
func (r *rig) downloadsTitles(t *testing.T) string {
	_, _, rows := ask(t, r.sock, "downloads")
	var out []string
	for _, row := range rows {
		out = append(out, row[2])
	}
	return strings.Join(out, " | ")
}

func TestPlaylistName(t *testing.T) {
	long := strings.Repeat("Ж", 50) // 100 bytes
	got := playlistName(long)
	if len(got) > 63 || !utf8.ValidString(got) || got != strings.Repeat("Ж", 31) {
		t.Errorf("%q (%d bytes)", got, len(got))
	}
	for in, want := range map[string]string{"a/b:c": "abc", "": "Playlist", " . ": "Playlist", `<>:"/\|?*`: "Playlist",
		"Vol. 2 ": "Vol. 2", "Mix\t1": "Mix1"} {
		if got := playlistName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A saved playlist, or Liked Songs, becomes a playlist file of its saved songs in Yandex's order;
// an album doesn't.
func TestPlaylistWritten(t *testing.T) {
	t.Run("playlist", func(t *testing.T) {
		r := libRig(t, nil, "")
		ask(t, r.sock, "save", "playlist:7:3")
		want := lines(r.albumSong(1), r.albumSong(2))
		waitFor(t, "Mine.m3u", func() bool { return readFile(r.playlist("Mine")) == want })
	})
	t.Run("failed song left out", func(t *testing.T) {
		f := newFakeYandex(t)
		f.set(func(f *fakeYandex) { f.songStatus = map[string]int{"2": 404} })
		r := libRig(t, f, "")
		ask(t, r.sock, "save", "playlist:7:3")
		want := lines(r.albumSong(1))
		waitFor(t, "Mine.m3u", func() bool { return readFile(r.playlist("Mine")) == want })
	})
	t.Run("liked", func(t *testing.T) {
		f := newFakeYandex(t)
		f.set(func(f *fakeYandex) { f.liked, f.disliked = map[string]bool{"1": true}, map[string]bool{} })
		r := libRig(t, f, "")
		ask(t, r.sock, "save", "liked")
		want := lines(r.albumSong(1))
		waitFor(t, "Yandex Liked Songs.m3u", func() bool { return readFile(r.playlist("Yandex Liked Songs")) == want })
	})
	t.Run("album", func(t *testing.T) {
		r := libRig(t, nil, "")
		ask(t, r.sock, "save", "album:100")
		// The Library line shows once the queue has emptied and the app has looked at the Library.
		waitFor(t, "the Library line", func() bool {
			return strings.Contains(r.downloadsTitles(t), "Run Update Library to see new songs")
		})
		if entries, _ := os.ReadDir(r.playlistDir()); len(entries) != 0 {
			t.Fatalf("playlist files %v", entries)
		}
	})
}

// A playlist that isn't on the Playlists page (one found by search) is named by its own title, and
// one with no title by a readable name, never by its key.
func TestFoundPlaylistNamed(t *testing.T) {
	t.Run("titled", func(t *testing.T) {
		r := libRig(t, nil, "")
		ask(t, r.sock, "save", "playlist:44:8")
		want := lines(r.albumSong(1), r.albumSong(2), r.albumSong(3))
		waitFor(t, "Found.m3u", func() bool { return readFile(r.playlist("Found")) == want })
	})
	t.Run("no title", func(t *testing.T) {
		f := newFakeYandex(t)
		f.set(func(f *fakeYandex) { f.foundTitle = "-" })
		r := libRig(t, f, "")
		ask(t, r.sock, "save", "playlist:44:8")
		want := lines(r.albumSong(1), r.albumSong(2), r.albumSong(3))
		waitFor(t, "Yandex Playlist.m3u", func() bool { return readFile(r.playlist("Yandex Playlist")) == want })
	})
}

// A playlist holding a track that is saved as a book's chapter leaves the chapter out: a playlist
// file never points into the Audiobooks folder.
func TestPlaylistLeavesOutChapters(t *testing.T) {
	f := newFakeYandex(t)
	r := libRig(t, f, "")
	saveFakeBook(t, r)
	f.set(func(f *fakeYandex) { f.topSong = 901 }) // the playlist starts with the book's first chapter
	ask(t, r.sock, "save", "playlist:7:3")
	want := lines(r.albumSong(1), r.albumSong(2))
	waitFor(t, "Mine.m3u", func() bool { return readFile(r.playlist("Mine")) == want })
}

// Saving a playlist again, after a song was added to it on Yandex, writes it again whole.
func TestPlaylistWrittenAgain(t *testing.T) {
	f := newFakeYandex(t)
	r := libRig(t, f, "")
	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "two songs", func() bool { return readFile(r.playlist("Mine")) == lines(r.albumSong(1), r.albumSong(2)) })
	f.set(func(f *fakeYandex) { f.mineSize = 3 })
	r.d.lists.clear() // the playlist as Yandex has it now, not as the page kept it
	ask(t, r.sock, "save", "playlist:7:3")
	want := lines(r.albumSong(1), r.albumSong(2), r.albumSong(3))
	waitFor(t, "three songs", func() bool { return readFile(r.playlist("Mine")) == want })
	if entries, _ := os.ReadDir(r.playlistDir()); len(entries) != 1 {
		t.Fatalf("playlist files %v", entries)
	}
}

// Where Q2 Pod can be asked, the emptied queue asks for Update Library and the playlist's import:
// add for a new name, import once the name is the app's. Elsewhere nothing is asked and the
// Downloads page says to run Update Library.
func TestLibraryAsked(t *testing.T) {
	t.Run("library", func(t *testing.T) {
		r := libRig(t, nil, "library")
		ask(t, r.sock, "save", "playlist:7:3")
		waitFor(t, "the request", func() bool { return len(r.requestLines()) == 3 })
		got := r.requestLines()
		if _, err := strconv.ParseInt(got[0], 10, 64); err != nil || got[1] != "scan" || got[2] != "add "+r.playlist("Mine") {
			t.Fatalf("request %q", got)
		}
		r.answerLibrary(t, got[0]+" ok\n")
		waitFor(t, "the name kept", func() bool { return r.owned()["playlist:7:3"] == "Mine" })

		ask(t, r.sock, "save", "playlist:7:3") // its songs are saved: the playlist is written at once
		waitFor(t, "a new request", func() bool { l := r.requestLines(); return len(l) > 0 && l[0] != got[0] })
		again := r.requestLines()
		if len(again) != 3 || again[1] != "scan" || again[2] != "import "+r.playlist("Mine") {
			t.Fatalf("request %q", again)
		}
	})
	t.Run("no library", func(t *testing.T) {
		r := libRig(t, nil, "progress")
		ask(t, r.sock, "save", "playlist:7:3")
		waitFor(t, "the Library line", func() bool {
			return strings.Contains(r.downloadsTitles(t), "Run Update Library to see new songs")
		})
		if !exists(r.playlist("Mine")) {
			t.Fatal("no playlist file")
		}
		if exists(r.libraryRequest()) {
			t.Fatalf("a request was written: %q", r.requestLines())
		}
	})
}

// A name the user's own playlist has is never taken over: the app's file becomes "<name> (Yandex)"
// and is added again. The answer is still handled after the app restarts, and a playlist file of
// the user's is never written over.
func TestPlaylistNameTaken(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.liked, f.disliked = map[string]bool{"1": true}, map[string]bool{} })
	var users string
	r := libRig(t, f, "library")
	users = r.playlist("Yandex Liked Songs")
	os.MkdirAll(r.playlistDir(), 0o755)
	os.WriteFile(users, []byte("the user's own\n"), 0o644)

	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "the request", func() bool { return len(r.requestLines()) == 3 })
	first := r.requestLines()
	r.restart(t)
	r.answerLibrary(t, first[0]+" ok\nexists "+r.playlist("Mine")+"\n")
	want := lines(r.albumSong(1), r.albumSong(2))
	waitFor(t, "the file renamed", func() bool { return readFile(r.playlist("Mine (Yandex)")) == want })
	if exists(r.playlist("Mine")) {
		t.Fatal("Mine.m3u left behind")
	}
	waitFor(t, "a new request", func() bool { l := r.requestLines(); return len(l) > 0 && l[0] != first[0] })
	second := r.requestLines()
	if len(second) != 3 || second[2] != "add "+r.playlist("Mine (Yandex)") {
		t.Fatalf("request %q", second)
	}
	if _, owned := r.owned()["playlist:7:3"]; owned {
		t.Fatal("the name the user has was recorded as the app's")
	}
	r.answerLibrary(t, second[0]+" ok\n")
	waitFor(t, "the new name kept", func() bool { return r.owned()["playlist:7:3"] == "Mine (Yandex)" })

	// A playlist file of the user's with the name Liked Songs would have: the app writes its own.
	ask(t, r.sock, "save", "liked")
	waitFor(t, "liked written", func() bool { return readFile(r.playlist("Yandex Liked Songs (Yandex)")) == lines(r.albumSong(1)) })
	if got := readFile(users); got != "the user's own\n" {
		t.Fatalf("the user's file holds %q", got)
	}
}

// While the request waits for playback to stop, the Downloads page says so; an answer with an
// error is shown, and not asked again.
func TestLibraryWaitsForPlayback(t *testing.T) {
	r := libRig(t, nil, "library")
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "the request", func() bool { return len(r.requestLines()) == 2 })
	if got := r.downloadsTitles(t); !strings.Contains(got, "The Library updates when playback stops") {
		t.Fatalf("rows %s", got)
	}
	seq := r.requestLines()[0]
	r.answerLibrary(t, seq+" ok\n")
	waitFor(t, "the line gone", func() bool { return r.downloadsTitles(t) == "Nothing in the queue" })

	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "a new request", func() bool { l := r.requestLines(); return len(l) == 3 && l[0] != seq })
	seq = r.requestLines()[0]
	r.answerLibrary(t, seq+" error Couldn't import Mine\n")
	waitFor(t, "the error shown", func() bool {
		_, _, rows := ask(t, r.sock, "downloads")
		return len(rows) > 0 && rows[0][0] == "info" && rows[0][2] == "The Library couldn't be updated" &&
			rows[0][3] == "Couldn't import Mine"
	})
	time.Sleep(200 * time.Millisecond)
	if l := r.requestLines(); l[0] != seq {
		t.Fatalf("asked again: %q", l)
	}
}

// Two playlists with one title get two names: the second has its owner and number added.
func TestTwoPlaylistsSameTitle(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.theirsTitle = "Mine" })
	r := libRig(t, f, "")
	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "Mine.m3u", func() bool { return readFile(r.playlist("Mine")) == lines(r.albumSong(1), r.albumSong(2)) })
	ask(t, r.sock, "save", "playlist:9:5")
	want := lines(r.albumSong(1), r.albumSong(2), r.albumSong(3))
	waitFor(t, "Mine (9-5).m3u", func() bool { return readFile(r.playlist("Mine (9-5)")) == want })
	if got := readFile(r.playlist("Mine")); got != lines(r.albumSong(1), r.albumSong(2)) {
		t.Fatalf("Mine.m3u holds %q", got)
	}
}

// unknownThenExists checks what follows an add whose answer was never read: asked again with add
// and answered "exists", the playlist may be the app's own earlier import, so the app makes no
// "(Yandex)" copy and sends no import. It keeps its file current and says to import by hand.
func unknownThenExists(t *testing.T, r *rig, first string) {
	t.Helper()
	waitFor(t, "the add sent again", func() bool { l := r.requestLines(); return len(l) == 3 && l[0] != first })
	again := r.requestLines()
	if again[2] != "add "+r.playlist("Mine") {
		t.Fatalf("request %q", again)
	}
	r.answerLibrary(t, again[0]+" ok\nexists "+r.playlist("Mine")+"\n")
	waitFor(t, "the line to import by hand", func() bool {
		_, _, rows := ask(t, r.sock, "downloads")
		return len(rows) > 0 && rows[0][2] == "Run Update Library to see new songs" &&
			rows[0][3] == "Saved playlists: run Import Playlists"
	})
	if exists(r.playlist("Mine (Yandex)")) {
		t.Fatal("a (Yandex) copy was made")
	}
	if _, owned := r.owned()["playlist:7:3"]; owned {
		t.Fatal("the name was recorded as the app's")
	}
	want := lines(r.albumSong(1), r.albumSong(2))
	if got := readFile(r.playlist("Mine")); got != want {
		t.Fatalf("Mine.m3u holds %q", got)
	}
	// Saved again, the file is written again with the new song, and nothing is asked for it.
	r.f.set(func(f *fakeYandex) { f.mineSize = 3 })
	r.d.lists.clear()
	ask(t, r.sock, "save", "playlist:7:3")
	want = lines(r.albumSong(1), r.albumSong(2), r.albumSong(3))
	waitFor(t, "Mine.m3u current", func() bool { return readFile(r.playlist("Mine")) == want })
	time.Sleep(300 * time.Millisecond)
	for _, l := range r.requestLines() {
		if strings.Contains(l, "Mine") && l != again[2] {
			t.Fatalf("asked again: %q", r.requestLines())
		}
	}
	if exists(r.playlist("Mine (Yandex)")) {
		t.Fatal("a (Yandex) copy was made")
	}
}

// The Q2 was switched off after the firmware may have run the request: its answer and the request
// are gone. The add may have gone in, so an "exists" for it can't be taken for the user's.
func TestLibraryAnswerLost(t *testing.T) {
	r := libRig(t, nil, "library")
	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "the request", func() bool { return len(r.requestLines()) == 3 })
	first := r.requestLines()[0]
	r.d.shutdown()
	r.waitDone(t, "for the power-off")
	os.Remove(r.libraryRequest())
	os.Remove(r.libraryRequest() + ".done")
	r.launch(t)
	waitFor(t, "signed in again", func() bool { return r.d.authState() == authOK })
	unknownThenExists(t, r, first)
}

// An error answer may come after some adds went in: those adds are as unknown as a lost answer's.
func TestLibraryErrorThenExists(t *testing.T) {
	r := libRig(t, nil, "library")
	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "the request", func() bool { return len(r.requestLines()) == 3 })
	first := r.requestLines()[0]
	r.answerLibrary(t, first+" error Couldn't import Other\n")
	waitFor(t, "the error shown", func() bool { return strings.Contains(r.downloadsTitles(t), "The Library couldn't be updated") })
	ask(t, r.sock, "save", "playlist:7:3") // saved again: written, and its add sent again
	unknownThenExists(t, r, first)
}

// The app stopped with songs saved and others waiting; after the restart the rest are cleared. The
// songs saved before the restart are still asked to be added to the Library.
func TestScanAskedAfterRestart(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	defer close(hold)
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"2": hold} })
	r := libRig(t, f, "library")
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "song 1 saved, 2 under way", func() bool { cur, _, _ := r.queueIDs(); return r.isSaved("1") && cur == "2" })
	r.restart(t)
	if l := r.requestLines(); l != nil {
		t.Fatalf("asked before the queue was done: %q", l)
	}
	ask(t, r.sock, "clearqueue")
	waitFor(t, "the request", func() bool { l := r.requestLines(); return len(l) == 2 && l[1] == "scan" })
}

// Chapters are not the Library's business: once it was asked to add the songs saved, a chapter
// saved or removed doesn't have it asked again when the queue empties.
func TestChaptersDontAskLibrary(t *testing.T) {
	r := libRig(t, nil, "library")
	ask(t, r.sock, "save", "1#2#album:100")
	waitFor(t, "the request", func() bool { l := r.requestLines(); return len(l) == 2 && l[1] == "scan" })
	r.answerLibrary(t, r.requestLines()[0]+" ok\n")
	waitFor(t, "the answer read", func() bool {
		r.d.lib.mu.Lock()
		defer r.d.lib.mu.Unlock()
		return r.d.lib.st.Seq == ""
	})
	os.Remove(r.libraryRequest()) // as Q2 Pod does once it has answered
	os.Remove(r.libraryRequest() + ".done")
	for _, change := range []func(){
		func() { r.d.saved.add("901", r.chapterFile(1)) },
		func() { r.d.saved.forget("901") },
	} {
		change()
		r.d.queueDrained()
		time.Sleep(300 * time.Millisecond) // the library looks every 50 ms
		if exists(r.libraryRequest()) {
			t.Fatalf("Update Library was asked for a chapter: %q", r.requestLines())
		}
	}
}

// The queue stalls with the card full after saving songs: those are asked to be added to the
// Library now, not only once the queue empties.
func TestScanAskedWhenQueueStalls(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"2": hold} })
	r := libRig(t, f, "library")
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "song 2 under way", func() bool { cur, _, _ := r.queueIDs(); return cur == "2" })
	r.free.Store(minFree - 1)
	close(hold)
	waitFor(t, "stalled", func() bool { return r.stalled() == "card_full" })
	waitFor(t, "the request", func() bool { l := r.requestLines(); return len(l) == 2 && l[1] == "scan" })
}

// A song saved just as the app is told to stop still completes its playlist: the playlist file is
// written and the Library asked for before the app has stopped.
func TestSongSavedAsAppStops(t *testing.T) {
	r := libRig(t, nil, "library")
	syncFile = func(f *os.File) error {
		if strings.Contains(f.Name(), "[2]") {
			r.d.shutdown()
			<-r.d.ctx.Done()
		}
		return f.Sync()
	}
	t.Cleanup(func() { syncFile = (*os.File).Sync })
	ask(t, r.sock, "save", "playlist:7:3")
	r.waitDone(t, "stopping")
	if got, want := readFile(r.playlist("Mine")), lines(r.albumSong(1), r.albumSong(2)); got != want {
		t.Fatalf("Mine.m3u holds %q, want %q", got, want)
	}
	if l := r.requestLines(); len(l) != 3 || l[1] != "scan" || l[2] != "add "+r.playlist("Mine") {
		t.Fatalf("request %q", l)
	}
}

// A playlist the queue file still lists, with none of its songs left to save (the app stopped
// before writing it), is written at the start.
func TestLoadedListWrittenAtStart(t *testing.T) {
	r := libRig(t, nil, "", func(r *rig) {
		b, _ := json.Marshal(queueFile{Lists: map[string]listInfo{"playlist:7:3": {Name: "Mine", IDs: []string{"1", "2"}}}})
		os.WriteFile(filepath.Join(r.dir, "queue.json"), b, 0o644)
		for _, n := range []int{1, 2} {
			os.MkdirAll(filepath.Dir(r.albumSong(n)), 0o755)
			os.WriteFile(r.albumSong(n), []byte("saved"), 0o644)
		}
	})
	want := lines(r.albumSong(1), r.albumSong(2))
	waitFor(t, "Mine.m3u", func() bool { return readFile(r.playlist("Mine")) == want })
	waitFor(t, "the queue file gone", func() bool { return !exists(r.queueFile()) })
}

// ownedPlaylist saves playlist:7:3 (songs 1 and 2) and has Q2 Pod accept it, so the app owns the
// playlist "Mine"; it returns the two songs' paths as the file lists them.
func ownedPlaylist(t *testing.T, r *rig) (one, two string) {
	t.Helper()
	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "the request", func() bool { return len(r.requestLines()) == 3 })
	r.answerLibrary(t, r.requestLines()[0]+" ok\n")
	waitFor(t, "the name kept", func() bool { return r.owned()["playlist:7:3"] == "Mine" })
	one, _ = r.d.saved.path("1")
	two, _ = r.d.saved.path("2")
	return one, two
}

// A deleted song leaves the saved playlists that listed it; the others keep their order, and the
// playlist is imported again.
func TestDeleteRewritesPlaylist(t *testing.T) {
	r := libRig(t, nil, "library")
	one, two := ownedPlaylist(t, r)
	if got := readFile(r.playlist("Mine")); got != lines(one, two) {
		t.Fatalf("playlist before: %q", got)
	}
	first := r.requestLines()[0]
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "deletepicked")
	waitFor(t, "the playlist rewritten", func() bool { return readFile(r.playlist("Mine")) == lines(two) })
	waitFor(t, "a new request", func() bool { l := r.requestLines(); return len(l) > 0 && l[0] != first })
	if got := r.requestLines(); len(got) != 3 || got[1] != "scan" || got[2] != "import "+r.playlist("Mine") {
		t.Fatalf("request %q", got)
	}
}

func TestDeleteAsksLibrary(t *testing.T) {
	t.Run("library", func(t *testing.T) {
		r := libRig(t, nil, "library")
		ask(t, r.sock, "save", "album:100")
		waitFor(t, "the request", func() bool { return len(r.requestLines()) == 2 })
		first := r.requestLines()[0]
		r.answerLibrary(t, first+" ok\n")
		ask(t, r.sock, "tick", "3")
		ask(t, r.sock, "deletepicked")
		waitFor(t, "a new request", func() bool { l := r.requestLines(); return len(l) > 0 && l[0] != first })
		if got := r.requestLines(); len(got) != 2 || got[1] != "scan" {
			t.Fatalf("request %q", got)
		}
	})
	t.Run("no library", func(t *testing.T) {
		r := libRig(t, nil, "progress")
		ask(t, r.sock, "save", "album:100")
		waitFor(t, "three songs saved", func() bool { return r.isSaved("3") })
		ask(t, r.sock, "tick", "3")
		ask(t, r.sock, "deletepicked")
		waitFor(t, "song 3 gone", func() bool { return !r.isSaved("3") })
		waitFor(t, "the Library line", func() bool {
			return strings.Contains(r.downloadsTitles(t), "Run Update Library to see new songs")
		})
		if exists(r.libraryRequest()) {
			t.Fatalf("a request was written: %q", r.requestLines())
		}
	})
}

// A playlist file that isn't the app's is left as it is, though it lists a deleted song.
func TestDeleteLeavesOthersPlaylists(t *testing.T) {
	r := libRig(t, nil, "library")
	one, two := ownedPlaylist(t, r)
	theirs := r.playlist("Road trip")
	os.WriteFile(theirs, []byte(lines(one, two)), 0o644)
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "deletepicked")
	waitFor(t, "the app's playlist rewritten", func() bool { return readFile(r.playlist("Mine")) == lines(two) })
	if got := readFile(theirs); got != lines(one, two) {
		t.Fatalf("the user's playlist was changed: %q", got)
	}
}

// A delete the app was killed in the middle of is finished at the next start: the song goes, and
// Q2 Pod is asked to read its Library again.
func TestDeleteFinishedAfterRestart(t *testing.T) {
	var song string
	r := libRig(t, nil, "library", func(r *rig) {
		song = filepath.Join(r.savedRoot(), "Artist", "2024 - Album", "01 - Song 1 [1].mp3")
		os.MkdirAll(filepath.Dir(song), 0o755)
		os.WriteFile(song, []byte("x"), 0o644)
		os.WriteFile(filepath.Join(r.dir, "library.json"), []byte(`{"del":["1"],"scan":true}`), 0o644)
	})
	waitFor(t, "the song gone", func() bool { return !exists(song) })
	waitFor(t, "the request", func() bool { l := r.requestLines(); return len(l) == 2 && l[1] == "scan" })
	waitFor(t, "the delete noted as done", func() bool {
		return !strings.Contains(readFile(filepath.Join(r.dir, "library.json")), `"del"`)
	})
}

// A delete waits for the card: with the card away it stays owed, and is done when the card is back.
func TestDeleteWaitsForCard(t *testing.T) {
	r := libRig(t, nil, "library")
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "three songs saved", func() bool { return r.isSaved("3") })
	ask(t, r.sock, "tick", "3")
	r.away.Store(true)
	ask(t, r.sock, "deletepicked")
	// The delete is held (in memory: its file is on the card that is away) and tried again.
	owed := func() int {
		r.d.lib.mu.Lock()
		defer r.d.lib.mu.Unlock()
		return len(r.d.lib.st.Del)
	}
	waitFor(t, "the delete kept", func() bool { return owed() == 1 })
	time.Sleep(3 * libraryPoll)
	if !r.isSaved("3") || owed() != 1 {
		t.Fatal("the song was forgotten, or the delete dropped, with the card away")
	}
	r.away.Store(false)
	waitFor(t, "song 3 gone", func() bool { return !r.isSaved("3") })
}

// A playlist that loses its last song has its file removed, and isn't sent to Q2 Pod again.
func TestDeleteEmptiesPlaylist(t *testing.T) {
	r := libRig(t, nil, "library")
	ownedPlaylist(t, r)
	first := r.requestLines()[0]
	ask(t, r.sock, "tick", "1")
	ask(t, r.sock, "tick", "2")
	ask(t, r.sock, "deletepicked")
	waitFor(t, "the playlist file gone", func() bool { return !exists(r.playlist("Mine")) })
	waitFor(t, "a new request", func() bool { l := r.requestLines(); return len(l) > 0 && l[0] != first })
	if got := r.requestLines(); len(got) != 2 || got[1] != "scan" {
		t.Fatalf("request %q", got)
	}
}

// Deleting only chapters doesn't ask Q2 Pod to read its Library again: books are not its business.
// Deleting a song with them does.
func TestDeleteBookSkipsLibraryScan(t *testing.T) {
	t.Run("book", func(t *testing.T) {
		r := libRig(t, nil, "library")
		saveFakeBook(t, r)
		ask(t, r.sock, "tickbook", fakeBookRef.Dir)
		ask(t, r.sock, "deletepicked")
		waitFor(t, "the book gone", func() bool { return !exists(filepath.Join(r.booksRoot(), fakeBookRef.Dir)) })
		time.Sleep(6 * libraryPoll)
		if exists(r.libraryRequest()) {
			t.Fatalf("Update Library was asked for a deleted book: %q", r.requestLines())
		}
		r.d.lib.mu.Lock()
		scan, del := r.d.lib.st.Scan, len(r.d.lib.st.Del)
		r.d.lib.mu.Unlock()
		if scan || del != 0 {
			t.Fatalf("scan %v, %d still owed", scan, del)
		}
	})
	t.Run("both", func(t *testing.T) {
		r := libRig(t, nil, "library")
		ask(t, r.sock, "save", "album:100")
		waitFor(t, "the request", func() bool { return len(r.requestLines()) == 2 })
		first := r.requestLines()[0]
		r.answerLibrary(t, first+" ok\n")
		saveFakeBook(t, r)
		ask(t, r.sock, "tick", "3")
		ask(t, r.sock, "tickbook", fakeBookRef.Dir)
		ask(t, r.sock, "deletepicked")
		waitFor(t, "a new request", func() bool { l := r.requestLines(); return len(l) > 0 && l[0] != first })
		if got := r.requestLines(); len(got) != 2 || got[1] != "scan" {
			t.Fatalf("request %q", got)
		}
		if r.isSaved("3") || exists(r.chapterFile(1)) {
			t.Fatal("the song or the book is still there")
		}
	})
}

// A book's delete waits for the card as a song's does: with the card away it stays owed, and is
// done when the card is back.
func TestDeleteBookWaitsForCard(t *testing.T) {
	r := libRig(t, nil, "library")
	saveFakeBook(t, r)
	ask(t, r.sock, "tickbook", fakeBookRef.Dir)
	r.away.Store(true)
	ask(t, r.sock, "deletepicked")
	owed := func() int {
		r.d.lib.mu.Lock()
		defer r.d.lib.mu.Unlock()
		return len(r.d.lib.st.Del)
	}
	waitFor(t, "the delete kept", func() bool { return owed() == 3 })
	time.Sleep(3 * libraryPoll)
	if !exists(r.chapterFile(1)) || !r.isSaved("901") || owed() != 3 {
		t.Fatal("a chapter was removed or forgotten, or the delete dropped, with the card away")
	}
	r.away.Store(false)
	r.d.lib.poke()
	waitFor(t, "the chapters gone", func() bool {
		return !exists(r.chapterFile(1)) && !exists(r.chapterFile(2)) && !exists(r.chapterFile(3))
	})
	waitFor(t, "the delete noted as done", func() bool { return owed() == 0 })
}

// A user who saved books but never a song has no "Yandex Music" folder: the book is deleted all the
// same, and the delete isn't left owed.
func TestDeleteBookWithoutSongsFolder(t *testing.T) {
	r := libRig(t, nil, "library")
	saveFakeBook(t, r)
	if err := os.RemoveAll(r.savedRoot()); err != nil {
		t.Fatal(err)
	}
	ask(t, r.sock, "tickbook", fakeBookRef.Dir)
	ask(t, r.sock, "deletepicked")
	waitFor(t, "the book gone", func() bool { return !exists(filepath.Join(r.booksRoot(), fakeBookRef.Dir)) })
	waitFor(t, "the delete noted as done", func() bool {
		r.d.lib.mu.Lock()
		defer r.d.lib.mu.Unlock()
		return len(r.d.lib.st.Del) == 0
	})
	if exists(r.savedRoot()) {
		t.Fatal("the delete made a Yandex Music folder")
	}
}

// A song is deleted with the Audiobooks folder gone: only the songs' folder is checked for a song.
func TestDeleteOneRootMissing(t *testing.T) {
	r := libRig(t, nil, "library")
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "three songs saved", func() bool { return r.isSaved("3") })
	ask(t, r.sock, "tick", "3")
	if err := os.RemoveAll(r.booksRoot()); err != nil {
		t.Fatal(err)
	}
	ask(t, r.sock, "deletepicked")
	waitFor(t, "song 3 gone", func() bool { return !r.isSaved("3") && !exists(r.albumSong(3)) })
}

// A delete still owed (its card away) outlives a Library request sent meanwhile, such as the one
// a finished download sends: the request starts a new record of what was sent, and must carry the
// delete over, or the songs ticked for deleting stay on the card.
func TestLibraryRequestKeepsOwedDelete(t *testing.T) {
	r := libRig(t, nil, "library")
	l := r.d.lib
	l.work.Lock()
	l.mu.Lock()
	l.st.Del, l.st.Scan = []string{"9"}, true
	l.mu.Unlock()
	r.d.askLibrary()
	l.mu.Lock()
	del, seq := l.st.Del, l.st.Seq
	l.mu.Unlock()
	l.work.Unlock()
	if seq == "" {
		t.Fatal("no Library request was sent")
	}
	if len(del) != 1 || del[0] != "9" {
		t.Fatalf("owed delete %v after a Library request", del)
	}
}
