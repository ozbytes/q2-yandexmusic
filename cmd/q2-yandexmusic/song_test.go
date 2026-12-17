package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waveRig is a signed-in app playing My Wave, with song 1 playing.
func waveRig(t *testing.T, f *fakeYandex) *rig {
	t.Helper()
	r := streamRig(t, f)
	ask(t, r.sock, "wave")
	r.play(t, 0)
	return r
}

func TestSongPage(t *testing.T) {
	r := waveRig(t, nil)
	status, msg, rows := ask(t, r.sock, "song")
	want := "info  Song 1 | action like Like | action dislike Dislike | action savesong Save to the Card"
	if status != "ok" || msg != "refresh" || shape(rows) != want {
		t.Fatalf("%s %s %s", status, msg, shape(rows))
	}
	if rows[0][3] != "Artist" || rows[1][4] != "1" || rows[2][4] != "1" || rows[2][3] != "Skip it and don't play it again" {
		t.Fatalf("rows %q", rows)
	}
}

func TestSongPageLiked(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.liked, f.disliked = map[string]bool{"1": true}, map[string]bool{} })
	r := waveRig(t, f)
	_, _, rows := ask(t, r.sock, "song")
	if shape(rows) != "info  Song 1 | action unlike Liked ✓ | action dislike Dislike | action savesong Save to the Card" || rows[1][3] != "Press to remove" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestLikeToggle(t *testing.T) {
	r := waveRig(t, nil)
	if _, msg, _ := ask(t, r.sock, "like", "1"); msg != "Liked" || !r.f.isLiked("1") {
		t.Fatalf("msg %q liked %v", msg, r.f.isLiked("1"))
	}
	if _, _, rows := ask(t, r.sock, "song"); rows[1][1] != "unlike" {
		t.Fatalf("%s", shape(rows))
	}
	if _, msg, _ := ask(t, r.sock, "unlike", "1"); msg != "Removed from your likes" || r.f.isLiked("1") {
		t.Fatalf("msg %q liked %v", msg, r.f.isLiked("1"))
	}
	waitFor(t, "like reported", hasReport(r.f, "like 1:100"))
	waitFor(t, "unlike reported", hasReport(r.f, "unlike 1:100"))
}

func TestLikeOffline(t *testing.T) {
	r := waveRig(t, nil)
	ask(t, r.sock, "song") // the likes are read while online
	r.f.set(func(f *fakeYandex) { f.offline = true })
	if status, _, _ := ask(t, r.sock, "like", "1"); status != "offline" {
		t.Fatalf("status %s", status)
	}
	if _, _, rows := ask(t, r.sock, "song"); rows[1][1] != "like" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestSongPageNothingPlaying(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "song")
	if shape(rows) != "info  Nothing from Yandex Music is playing" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestMenuNowPlaying(t *testing.T) {
	r := streamRig(t, nil)
	if _, _, rows := ask(t, r.sock, "menu"); strings.Contains(shape(rows), "Now Playing") {
		t.Fatalf("%s", shape(rows))
	}
	ask(t, r.sock, "wave")
	waitFor(t, "a song", func() bool { return r.hasSong("001 - ") })
	if _, _, rows := ask(t, r.sock, "menu"); rows[3][0] != "list" || rows[3][1] != "song" || rows[3][2] != "Now Playing" {
		t.Fatalf("%s", shape(rows))
	}
}

func TestQ2appMore(t *testing.T) {
	b, err := os.ReadFile("../../contrib/shanlingq2/q2app")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\nmore=song This Song\n") {
		t.Fatalf("q2app %q", b)
	}
}

// sessions are the session folders under stream/.
func (r *rig) sessions() []string {
	ds, _ := os.ReadDir(filepath.Join(r.dir, "stream"))
	var out []string
	for _, d := range ds {
		if d.IsDir() {
			out = append(out, d.Name())
		}
	}
	return out
}

func TestDislikeSkips(t *testing.T) {
	r := waveRig(t, nil)
	waitFor(t, "songs 1-4", func() bool { return len(r.songs()) == 4 })
	before := r.sessions()
	if _, msg, _ := ask(t, r.sock, "dislike", "1"); msg != "Disliked: skipping" {
		t.Fatalf("msg %q", msg)
	}
	r.f.mu.Lock()
	calls := strings.Join(r.f.likeCalls, ",")
	r.f.mu.Unlock()
	if calls != "dislikes add-multiple 1:100" {
		t.Fatalf("calls %s", calls)
	}
	waitFor(t, "dislike reported", func() bool {
		for _, rep := range r.f.reports() {
			if strings.HasPrefix(rep, "dislike 1:100 ") {
				return true
			}
		}
		return false
	})
	if after := r.sessions(); len(after) != 1 || len(before) != 1 || after[0] == before[0] {
		t.Fatalf("sessions before %v after %v", before, after)
	}
	// The moved songs first; a fourth may already be arriving, fetched ahead of the new folder.
	if got := strings.Join(r.songs(), "|"); !strings.HasPrefix(got, "001 - Song 2 [2].mp3|002 - Song 3 [3].mp3|003 - Song 4 [4].mp3") {
		t.Fatalf("songs %s", got)
	}
	b, _ := os.ReadFile(r.d.st.play)
	seq, dir, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
	if dir != r.session() || seq != filepath.Base(r.session()) {
		t.Fatalf(".play %q", b)
	}
	r.play(t, 0)
	waitFor(t, "fetching on in the new folder", func() bool { return r.hasSong("004 - Song 5 [5]") })
}

// A dislike with nothing fetched after the song: the new folder is named once its first song is in.
func TestDislikeLastFetched(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"2": gate, "3": gate} })
	r := waveRig(t, f)
	ask(t, r.sock, "dislike", "1")
	waitFor(t, "the old folder gone", func() bool { return len(r.songs()) == 0 })
	close(gate)
	waitFor(t, "song 2 first in the new folder", func() bool { return r.hasSong("001 - Song 2 [2]") })
	waitFor(t, ".play naming it", func() bool {
		b, _ := os.ReadFile(r.d.st.play)
		return strings.HasSuffix(strings.TrimSpace(string(b)), r.session())
	})
}

// A song still downloading when the one before it is disliked lands first in the new folder.
func TestDislikeMidDownload(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"3": gate} })
	r := streamRig(t, f)
	ask(t, r.sock, "wave")
	r.play(t, 0)
	r.play(t, 1) // song 2 playing; song 3 held
	ask(t, r.sock, "dislike", "2")
	close(gate)
	waitFor(t, "song 3 as 001", func() bool { return r.hasSong("001 - Song 3 [3]") })
}

// After a skip, the first song played in the new folder is reported as a new start.
func TestDislikeReportsMoves(t *testing.T) {
	r := waveRig(t, nil)
	waitFor(t, "songs 1-4", func() bool { return len(r.songs()) == 4 })
	ask(t, r.sock, "dislike", "1")
	waitFor(t, "the new folder", func() bool { return r.hasSong("001 - Song 2 [2]") })
	r.play(t, 0)
	waitFor(t, "trackStarted 2", hasReport(r.f, "trackStarted 2:100"))
}

// Right after a Dislike, before the Q2 plays the next song, the page keeps asking, so it shows
// that song as soon as it plays instead of freezing on "nothing playing".
func TestSongPageAfterDislike(t *testing.T) {
	r := waveRig(t, nil)
	waitFor(t, "songs 1-4", func() bool { return len(r.songs()) == 4 })
	ask(t, r.sock, "dislike", "1")
	if _, msg, rows := ask(t, r.sock, "song"); msg != "refresh" || rows[0][0] != "info" {
		t.Fatalf("msg %q rows %s", msg, shape(rows))
	}
	r.play(t, 0)
	if _, _, rows := ask(t, r.sock, "song"); rows[0][2] != "Song 2" {
		t.Fatalf("%s", shape(rows))
	}
}

// After a skip, songs are fetched ahead of the new folder's first, not of the old numbering.
func TestNearAfterSkip(t *testing.T) {
	r := streamRig(t, nil)
	s := r.d.st
	s.mu.Lock()
	s.pos, s.base = -1, 10
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !s.near(ctx, 10+streamAhead) {
		t.Fatal("waits for a song within reach of the new folder's first")
	}
}

// Once stopped (and so after Sign Out), the page has no old song to show or act on.
func TestStopForgetsSong(t *testing.T) {
	r := waveRig(t, nil)
	r.d.st.stop()
	if _, _, rows := ask(t, r.sock, "song"); rows[0][2] != "Nothing from Yandex Music is playing" {
		t.Fatalf("%s", shape(rows))
	}
	if status, _, _ := ask(t, r.sock, "dislike", "1"); status == "ok" {
		t.Fatal("disliked a song no longer playing")
	}
}

// Signed out, the page's actions are refused.
func TestSongOpsNeedSignIn(t *testing.T) {
	r := waveRig(t, nil)
	r.d.signOut()
	for _, op := range []string{"like", "unlike", "dislike"} {
		if status, _, _ := ask(t, r.sock, op, "1"); status == "ok" {
			t.Fatalf("%s accepted when signed out", op)
		}
	}
}

// playSaved makes the Q2 report a song saved to the card as the one it has, as Q2 Pod does when
// its capability file lists "playing".
func (r *rig) playSaved(t *testing.T, id string) {
	t.Helper()
	r.caps("playing")
	p := filepath.Join(r.d.saved.root, "Artist", "Album", "01 - Song "+id+" ["+id+"].mp3")
	if err := os.WriteFile(playingFile, []byte(p), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestThisSongForSavedSong(t *testing.T) {
	r := streamRig(t, nil)
	r.playSaved(t, "7")
	_, _, rows := ask(t, r.sock, "menu")
	if rows[3][0] != "list" || rows[3][1] != "song" || rows[3][2] != "Now Playing" {
		t.Fatalf("%s", shape(rows))
	}
	status, msg, rows := ask(t, r.sock, "song")
	if want := "info  Song 7 | action like Like | action dislike Dislike | info  On the card"; status != "ok" || msg != "refresh" || shape(rows) != want {
		t.Fatalf("%s %s %s", status, msg, shape(rows))
	}
	// A saved song isn't skipped by a Dislike, so its row doesn't say it would be.
	if rows[0][3] != "Artist" || rows[1][4] != "7" || rows[2][4] != "7" || rows[2][3] != "" {
		t.Fatalf("rows %q", rows)
	}
}

func TestLikeSavedSong(t *testing.T) {
	r := streamRig(t, nil)
	r.playSaved(t, "7")
	if _, msg, _ := ask(t, r.sock, "like", "7"); msg != "Liked" || !r.f.isLiked("7") {
		t.Fatalf("msg %q liked %v", msg, r.f.isLiked("7"))
	}
	if _, msg, _ := ask(t, r.sock, "unlike", "7"); msg != "Removed from your likes" || r.f.isLiked("7") {
		t.Fatalf("msg %q liked %v", msg, r.f.isLiked("7"))
	}
	r.f.mu.Lock()
	calls := strings.Join(r.f.likeCalls, ",")
	r.f.mu.Unlock()
	if calls != "likes add-multiple 7:100,likes remove 7:100" {
		t.Fatalf("calls %s", calls)
	}
}

func TestDislikeSavedSongDoesNotSkip(t *testing.T) {
	r := streamRig(t, nil)
	r.playSaved(t, "7")
	if status, msg, _ := ask(t, r.sock, "dislike", "7"); status != "ok" || msg != "Disliked" {
		t.Fatalf("%s %q", status, msg)
	}
	r.f.mu.Lock()
	calls := strings.Join(r.f.likeCalls, ",")
	r.f.mu.Unlock()
	if calls != "dislikes add-multiple 7:100" {
		t.Fatalf("calls %s", calls)
	}
	if _, err := os.Stat(r.d.st.play); err == nil {
		t.Fatal("a .play file was written")
	}
}

func TestThisSongIgnoresOtherMusic(t *testing.T) {
	r := streamRig(t, nil)
	other := filepath.Join(filepath.Dir(r.d.saved.root), "Music", "Song [7].mp3")
	inside := filepath.Join(r.d.saved.root, "Artist", "Song [7].mp3")
	cases := []struct{ name, caps, path string }{
		{"outside the folder", "playing", other},
		{"missing file", "playing", ""},
		{"no capability word", "pages", inside},
	}
	for _, c := range cases {
		os.Remove(playingFile)
		if c.path != "" {
			os.WriteFile(playingFile, []byte(c.path), 0o644)
		}
		r.caps(c.caps)
		if _, _, rows := ask(t, r.sock, "menu"); strings.Contains(shape(rows), "Now Playing") {
			t.Fatalf("%s: %s", c.name, shape(rows))
		}
		if _, _, rows := ask(t, r.sock, "song"); shape(rows) != "info  Nothing from Yandex Music is playing" {
			t.Fatalf("%s: %s", c.name, shape(rows))
		}
	}
}

func TestStreamSongWinsOverSaved(t *testing.T) {
	r := waveRig(t, nil)
	r.playSaved(t, "7")
	if _, _, rows := ask(t, r.sock, "song"); rows[0][2] != "Song 1" {
		t.Fatalf("%s", shape(rows))
	}
}

// This Song offers to save the song playing; once it is on the card the page says so.
func TestSaveFromThisSong(t *testing.T) {
	writeEvery = 100 * time.Millisecond
	t.Cleanup(func() { writeEvery = time.Second })
	r := waveRig(t, nil)
	_, _, rows := ask(t, r.sock, "song")
	if row := rows[3]; row[0] != "action" || row[1] != "savesong" || row[4] != "1" {
		t.Fatalf("the save row: %q", row)
	}
	if status, msg, _ := ask(t, r.sock, "savesong", "1"); status != "ok" || msg != "Saving to the card" {
		t.Fatalf("savesong: %s %q", status, msg)
	}
	if _, msg, _ := ask(t, r.sock, "savesong", "1"); msg != "Already in the queue" && msg != "Already saved" {
		t.Fatalf("a second press: %q", msg)
	}
	waitFor(t, "song 1 saved", func() bool { return r.isSaved("1") })
	_, _, rows = ask(t, r.sock, "song")
	if shape(rows[3:]) != "info  On the card" {
		t.Fatalf("after saving: %s", shape(rows))
	}
	if _, msg, _ := ask(t, r.sock, "savesong", "1"); msg != "Already saved" {
		t.Fatalf("pressing again once saved: %q", msg)
	}
}

// Only a song of the playing session can be saved from the page.
func TestSaveFromThisSongOtherID(t *testing.T) {
	r := waveRig(t, nil)
	if status, msg, _ := ask(t, r.sock, "savesong", "999"); status != "error" || msg != "That song isn't playing any more" {
		t.Fatalf("%s %q", status, msg)
	}
	if cur, waiting, _ := r.queueIDs(); cur != "" || len(waiting) != 0 {
		t.Fatalf("queued: %q %v", cur, waiting)
	}
}
