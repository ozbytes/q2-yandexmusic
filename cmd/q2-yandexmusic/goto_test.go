package main

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestSongID(t *testing.T) {
	dir := "/mnt/mmc/.yandexmusic"
	for path, want := range map[string]string{
		"/mnt/mmc/.yandexmusic/stream/3/001 - Song [123].mp3":   "123",
		"/mnt/mmc/.yandexmusic/stream/3/002 - A [b] [456].flac": "456",
	} {
		if id, ok := songID(dir, path); !ok || id != want {
			t.Errorf("%s: %q %v, want %q", path, id, ok, want)
		}
	}
	for _, path := range []string{
		"/mnt/mmc/Music/x [1].mp3",
		"/mnt/mmc/.yandexmusic/stream/3/no id.mp3",
		"/mnt/mmc/.yandexmusic/../Music/x [1].mp3",
		"/mnt/mmc/.yandexmusicx/x [1].mp3",
		"",
	} {
		if id, ok := songID(dir, path); ok {
			t.Errorf("%q is the app's song %q", path, id)
		}
	}
}

func trackRequests(f *fakeYandex) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.trackRequests
}

// Go to Album on a song the app is playing opens that album's page, as the app's own album row does.
func TestGotoAlbum(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "play", "##album:100")
	waitFor(t, "song 2", func() bool { return r.hasSong("002 - Song 2 [2]") })
	_, _, want := ask(t, r.sock, "tracks", "album:100")
	status, _, rows := ask(t, r.sock, "goto", "album", filepath.Join(r.session(), "002 - Song 2 [2].mp3"))
	if status != "ok" || fmt.Sprint(rows) != fmt.Sprint(want) {
		t.Fatalf("%s %q, want %q", status, rows, want)
	}
	if n := trackRequests(r.f); n != 0 {
		t.Fatalf("a song the session has was looked up %d times", n)
	}
}

// With tabs, Go to Artist is Top Songs and Albums; the Albums tab is the albums alone.
func TestGotoArtistSections(t *testing.T) {
	r := streamRig(t, nil)
	r.caps("pages sections art goto")
	path := filepath.Join(r.dir, "stream", "1", "001 - Song 1 [1].mp3")
	_, msg, rows := ask(t, r.sock, "goto", "artist", path)
	if msg != "sections" || shape(rows) != "list tracks Top Songs | list artistalbums Albums" ||
		rows[0][4] != "artist:3" || rows[1][4] != "3" {
		t.Fatalf("%q %q", msg, rows)
	}
	if _, _, rows := ask(t, r.sock, "artistalbums", "3"); shape(rows) != "list tracks Album" || rows[0][4] != "album:100" {
		t.Fatalf("albums tab %q", rows)
	}
}

// Without tabs, Go to Artist is the artist's ordinary page.
func TestGotoArtistPlain(t *testing.T) {
	r := streamRig(t, nil)
	_, _, want := ask(t, r.sock, "artist", "3")
	_, msg, rows := ask(t, r.sock, "goto", "artist", filepath.Join(r.dir, "stream", "1", "001 - Song 1 [1].mp3"))
	if msg == "sections" || fmt.Sprint(rows) != fmt.Sprint(want) {
		t.Fatalf("%q %q, want %q", msg, rows, want)
	}
}

// A song from a session the app no longer holds (a restart, or long ago) is looked up on Yandex.
func TestGotoAfterRestart(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "goto", "album", filepath.Join(r.dir, "stream", "99", "005 - Song 5 [5].mp3"))
	if len(rows) != 5 || rows[0][4] != "##album:100" {
		t.Fatalf("%q", rows)
	}
	if n := trackRequests(r.f); n != 1 {
		t.Fatalf("looked up %d times", n)
	}
}

// Go to on anything but the app's songs says so and asks Yandex nothing.
func TestGotoRejectsOtherPaths(t *testing.T) {
	r := streamRig(t, nil)
	for _, path := range []string{
		filepath.Join(filepath.Dir(r.dir), "Music", "x [1].mp3"),
		filepath.Join(r.dir, "stream", "3", "no id.mp3"),
		filepath.Join(r.dir, "..", "Music", "x [1].mp3"),
		r.dir + "x" + string(filepath.Separator) + "x [1].mp3",
	} {
		status, msg, _ := ask(t, r.sock, "goto", "album", path)
		if status != "error" || msg != langEN.t("goto_unknown") {
			t.Errorf("%s: %s %q", path, status, msg)
		}
	}
	if n := trackRequests(r.f); n != 0 {
		t.Fatalf("looked up %d times", n)
	}
}

func TestGotoSignedOut(t *testing.T) {
	r := newRig(t, nil, nil)
	waitFor(t, "signed out", func() bool { return r.d.authState() == authSignedOut })
	if status, _, _ := ask(t, r.sock, "goto", "album", filepath.Join(r.dir, "stream", "1", "001 - Song 1 [1].mp3")); status != "login" {
		t.Fatalf("status %s", status)
	}
}

// Go to often starts the app: its first request comes while the sign-in is still being checked,
// and a saved sign-in is used for it rather than refused.
func TestGotoWhileSignInChecked(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.accountHold = gate })
	r := newRig(t, f, withToken(fakeToken))
	t.Cleanup(func() { close(gate) }) // runs before the rig's shutdown
	status, _, rows := ask(t, r.sock, "goto", "album", filepath.Join(r.dir, "stream", "99", "005 - Song 5 [5].mp3"))
	if status != "ok" || len(rows) != 5 || rows[0][4] != "##album:100" {
		t.Fatalf("%s %q", status, rows)
	}
}

// Without Wi-Fi, Go to says so, not that the user must sign in.
func TestGotoOffline(t *testing.T) {
	r := streamRig(t, nil)
	r.f.set(func(f *fakeYandex) { f.offline = true })
	if status, _, _ := ask(t, r.sock, "goto", "album", filepath.Join(r.dir, "stream", "99", "005 - Song 5 [5].mp3")); status != "offline" {
		t.Fatalf("status %s", status)
	}
}

// A song looked up for Go to is looked up once: More… on its page asks again with a cursor.
func TestGotoLookupOnce(t *testing.T) {
	r := streamRig(t, nil)
	path := filepath.Join(r.dir, "stream", "99", "005 - Song 5 [5].mp3")
	ask(t, r.sock, "goto", "album", path)
	ask(t, r.sock, "goto", "album", path, "1")
	if n := trackRequests(r.f); n != 1 {
		t.Fatalf("looked up %d times", n)
	}
}

// Go to's two lookups (the song, then its album) share one reply's time: when the first was slow,
// the second answers Loading… sooner, in time for Q2 Pod.
func TestGotoKeepsToTheBudget(t *testing.T) {
	replyBudget, answerIn = time.Second, 800*time.Millisecond
	t.Cleanup(func() { replyBudget, answerIn = 13*time.Second, 8*time.Second })
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.trackDelay, f.listHold = 600*time.Millisecond, hold })
	t.Cleanup(func() { close(hold) })
	r := streamRig(t, f)
	start := time.Now()
	_, msg, rows := ask(t, r.sock, "goto", "album", filepath.Join(r.dir, "stream", "99", "005 - Song 5 [5].mp3"))
	took := time.Since(start)
	if msg != "refresh" || len(rows) != 1 {
		t.Fatalf("%q %q", msg, rows)
	}
	if took > 1250*time.Millisecond {
		t.Fatalf("answered after %v, with a second to answer in", took)
	}
}
