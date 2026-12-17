package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// saveRig is a signed-in app ready to save songs; prep runs before the start, as newRig's does.
// Its queue file may be written every 100 ms, so songs follow each other quickly.
func saveRig(t *testing.T, f *fakeYandex, prep func(r *rig)) *rig {
	t.Helper()
	writeEvery = 100 * time.Millisecond
	t.Cleanup(func() { writeEvery = time.Second })
	r := newRig(t, f, func(r *rig) {
		withToken(fakeToken)(r)
		if prep != nil {
			prep(r)
		}
	})
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	return r
}

// savedRoot is the "Yandex Music" folder beside the app's own.
func (r *rig) savedRoot() string { return filepath.Join(filepath.Dir(r.dir), "Yandex Music") }

// albumSong is where the fake's song n of album 100 is saved.
func (r *rig) albumSong(n int) string {
	return filepath.Join(r.savedRoot(), "Artist", "2024 - Album", fmt.Sprintf("%02d - Song %d [%d].mp3", n, n, n))
}

// isSaved is whether song id is saved at a file that is there.
func (r *rig) isSaved(id string) bool {
	p, ok := r.d.saved.path(id)
	return ok && exists(p)
}

// queueIDs is the queue's songs: the one under way, the waiting and the failed, by id.
func (r *rig) queueIDs() (cur string, waiting, failed []string) {
	c, _, _, w, f, _ := r.d.dl.snapshot()
	if c != nil {
		cur = c.Track.ID
	}
	for _, it := range w {
		waiting = append(waiting, it.Track.ID)
	}
	for _, it := range f {
		failed = append(failed, it.Track.ID)
	}
	return cur, waiting, failed
}

func (r *rig) stalled() string {
	_, _, _, _, _, s := r.d.dl.snapshot()
	return s
}

// files are every file under the saved folder, by path relative to it.
func (r *rig) files() []string {
	var out []string
	filepath.WalkDir(r.savedRoot(), func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(r.savedRoot(), p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func (r *rig) queueFile() string { return filepath.Join(r.dir, "queue.json") }

// restart stops the app and starts it again on the same folders.
func (r *rig) restart(t *testing.T) {
	t.Helper()
	r.d.shutdown()
	r.waitDone(t, "for the restart")
	r.launch(t)
	waitFor(t, "signed in again", func() bool { return r.d.authState() == authOK })
}

func TestSaveOneSong(t *testing.T) {
	r := saveRig(t, nil, nil)
	status, msg, _ := ask(t, r.sock, "save", "1#2#album:100")
	if status != "ok" || msg != "Saving to the card" {
		t.Fatalf("status %s, message %q", status, msg)
	}
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	if p, _ := r.d.saved.path("2"); p != r.albumSong(2) {
		t.Fatalf("saved at %s", p)
	}
	tag := openSong(t, r.albumSong(2))
	defer tag.Close()
	if tag.Title() != "Song 2" || tag.Artist() != "Artist" || tag.Album() != "Album" || tag.Year() != "2024" {
		t.Fatalf("tags %q %q %q %q", tag.Title(), tag.Artist(), tag.Album(), tag.Year())
	}
	if tf := tag.GetTextFrame(tag.CommonID("Track number/Position in set")); tf.Text != "2" {
		t.Fatalf("track %q", tf.Text)
	}
	if tf := tag.GetTextFrame("TPE2"); tf.Text != "Artist" {
		t.Fatalf("album artist %q", tf.Text)
	}
	if got := r.files(); len(got) != 1 {
		t.Fatalf("files %v", got)
	}
}

func TestSaveWholeList(t *testing.T) {
	for _, arg := range []string{"album:100", "##album:100"} {
		t.Run(arg, func(t *testing.T) {
			r := saveRig(t, nil, nil)
			if status, msg, _ := ask(t, r.sock, "save", arg); status != "ok" || msg != "Saving 3 songs" {
				t.Fatalf("status %s, message %q", status, msg)
			}
			// The songs are queued, or saved already if the queue was quick.
			if _, msg, _ := ask(t, r.sock, "save", arg); msg != "Already in the queue" && msg != "Already saved" {
				t.Fatalf("second ask: %q", msg)
			}
			waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
			if _, msg, _ := ask(t, r.sock, "save", arg); msg != "Already saved" {
				t.Fatalf("once saved: %q", msg)
			}
		})
	}
}

// A song Yandex marks unavailable, and one already on the card, are left out.
func TestSaveSkipsUnavailableAndSaved(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unavailable = map[string]bool{"3": true} })
	var mine string
	r := saveRig(t, f, func(r *rig) {
		mine = r.albumSong(1)
		os.MkdirAll(filepath.Dir(mine), 0o755)
		os.WriteFile(mine, []byte("the user's own"), 0o644)
	})
	if _, msg, _ := ask(t, r.sock, "save", "album:100"); msg != "Saving to the card" {
		t.Fatalf("message %q", msg)
	}
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	time.Sleep(100 * time.Millisecond)
	if f.wasServed("1") || f.wasServed("3") {
		t.Fatal("a saved or unavailable song was downloaded")
	}
	if b, _ := os.ReadFile(mine); string(b) != "the user's own" {
		t.Fatalf("the saved song was changed: %q", b)
	}
	if _, msg, _ := ask(t, r.sock, "save", "2#3#album:100"); msg != "Not available" {
		t.Fatalf("an unavailable song: %q", msg)
	}
}

func TestQueueOneAtATime(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "a song under way", func() bool { cur, _, _ := r.queueIDs(); return cur != "" })
	time.Sleep(300 * time.Millisecond)
	cur, waiting, _ := r.queueIDs()
	f.mu.Lock()
	n := f.cdnRequests
	f.mu.Unlock()
	if cur != "1" || strings.Join(waiting, ",") != "2,3" || n != 1 {
		t.Fatalf("under way %q, waiting %v, downloads %d", cur, waiting, n)
	}
	if !r.d.dl.working() || !r.d.dl.downloading() {
		t.Fatal("not working while a song downloads")
	}
	close(hold)
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	waitFor(t, "the queue idle", func() bool { return !r.d.dl.working() && !r.d.dl.downloading() })
}

// Stopped with a song under way and two waiting, the app starts again with all three queued, the
// half-written song gone, and saves them.
func TestQueueSurvivesRestart(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"1": hold} })
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "album:100")
	part := r.albumSong(1) + ".part"
	waitFor(t, "song 1 being written", func() bool { return exists(part) })
	r.d.shutdown()
	r.waitDone(t, "stopping")
	if exists(part) {
		t.Fatal("the .part is left after stopping")
	}
	b, _ := os.ReadFile(r.queueFile())
	var q queueFile
	if err := json.Unmarshal(b, &q); err != nil || q.Current != nil || len(q.Waiting) != 3 || q.Waiting[0].Track.ID != "1" ||
		q.Waiting[0].Tries != 0 {
		t.Fatalf("queue.json %s (%v)", b, err)
	}
	close(hold)
	r.restart(t)
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	for _, name := range r.files() {
		if strings.HasSuffix(name, ".part") {
			t.Fatalf("left over: %s", name)
		}
	}
	waitFor(t, "the queue file gone", func() bool { return !exists(r.queueFile()) })
}

// A song that was under way when the app died twice before, and once more now, goes to the failed
// list instead of being tried a fourth time; the rest are saved.
func TestCrashGuard(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, func(r *rig) {
		q := queueFile{Current: &item{Track: fakeTrack(1), Tries: 2},
			Waiting: []item{{Track: fakeTrack(2)}, {Track: fakeTrack(3)}}}
		b, _ := json.Marshal(q)
		os.WriteFile(filepath.Join(r.dir, "queue.json"), b, 0o644)
		// What the app was writing when it died, which the start removes.
		os.MkdirAll(filepath.Join(r.savedRoot(), "Artist", "Album"), 0o755)
		os.WriteFile(filepath.Join(r.savedRoot(), "Artist", "Album", "Song 1 [1].mp3.part"), []byte("half"), 0o644)
	})
	waitFor(t, "songs 2 and 3 saved", func() bool { return r.isSaved("2") && r.isSaved("3") })
	_, _, _, _, failed, _ := r.d.dl.snapshot()
	if len(failed) != 1 || failed[0].Track.ID != "1" || failed[0].Err != "Failed three times" {
		t.Fatalf("failed %+v", failed)
	}
	if f.wasServed("1") || r.isSaved("1") {
		t.Fatal("song 1 was tried a fourth time")
	}
	for _, name := range r.files() {
		if strings.HasSuffix(name, ".part") {
			t.Fatalf("left over: %s", name)
		}
	}
}

// Without Wi-Fi the queue waits and says why; no song fails. Back online, it carries on.
func TestQueueWaitsOffline(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, nil)
	if _, _, rows := ask(t, r.sock, "tracks", "album:100"); len(rows) != 5 {
		t.Fatalf("the album isn't held: %d rows", len(rows))
	}
	f.set(func(f *fakeYandex) { f.offline = true })
	if _, msg, _ := ask(t, r.sock, "save", "album:100"); msg != "Saving 3 songs" {
		t.Fatalf("message %q", msg)
	}
	// Stalled, the queue doesn't count as working (between its tries, every retryIn).
	waitFor(t, "stalled", func() bool { return r.stalled() == "offline" && !r.d.dl.working() })
	time.Sleep(300 * time.Millisecond)
	// Song 1 is waiting, or under way again for a moment as the queue tries it once more.
	cur, waiting, failed := r.queueIDs()
	if queued := append([]string{cur}, waiting...); len(failed) != 0 || strings.Join(queued, ",") != "1,2,3" && strings.Join(queued, ",") != ",1,2,3" {
		t.Fatalf("under way %q, waiting %v, failed %v", cur, waiting, failed)
	}
	f.set(func(f *fakeYandex) { f.offline = false })
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	if s := r.stalled(); s != "" {
		t.Fatalf("still stalled: %s", s)
	}
}

// While the card is lent to USB storage the queue waits; when it is back the queue reads the saved
// folder again (the user may have changed it) and carries on.
func TestQueueWaitsForCard(t *testing.T) {
	r := saveRig(t, nil, nil)
	r.away.Store(true)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "stalled", func() bool { return r.stalled() == "card_away" })
	time.Sleep(200 * time.Millisecond)
	if got := r.files(); len(got) != 0 {
		t.Fatalf("written while the card was away: %v", got)
	}
	byHand := filepath.Join(r.savedRoot(), "Other", "01 - Copied [999].mp3")
	os.MkdirAll(filepath.Dir(byHand), 0o755)
	os.WriteFile(byHand, []byte("x"), 0o644)
	r.away.Store(false)
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	if !r.isSaved("999") {
		t.Fatal("the saved folder wasn't read again")
	}
}

func TestQueueStopsWhenCardFull(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, nil)
	r.free.Store(minFree - 1)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "stalled", func() bool { return r.stalled() == "card_full" })
	time.Sleep(200 * time.Millisecond)
	if got := r.files(); len(got) != 0 || f.fileInfoCount() != 0 {
		t.Fatalf("files %v, %d links asked for", got, f.fileInfoCount())
	}
	r.free.Store(1 << 40)
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
}

// A song Yandex refuses fails with a reason, and the queue moves on.
func TestQueueSongFails(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.songStatus = map[string]int{"2": 404} })
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "songs 1 and 3 saved", func() bool { return r.isSaved("1") && r.isSaved("3") })
	_, _, _, _, failed, _ := r.d.dl.snapshot()
	if len(failed) != 1 || failed[0].Track.ID != "2" || failed[0].Err != "Yandex Music refused that" {
		t.Fatalf("failed %+v", failed)
	}
	if r.isSaved("2") || exists(r.albumSong(2)+".part") {
		t.Fatal("the failed song left a file")
	}
}

// Yandex busy or down for a moment (a 5xx, 429 or 408 answer) is waited out like a dropped
// connection: the song isn't failed, and it is saved once Yandex answers again.
func TestQueueWaitsOutBusyYandex(t *testing.T) {
	for _, status := range []int{503, 429, 408} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := newFakeYandex(t)
			f.set(func(f *fakeYandex) { f.songStatus = map[string]int{"2": status} })
			r := saveRig(t, f, nil)
			ask(t, r.sock, "save", "album:100")
			waitFor(t, "stalled", func() bool { return r.stalled() == "yandex_busy" })
			time.Sleep(200 * time.Millisecond)
			// Song 2 is waiting first, or under way again for a moment as the queue tries it once more.
			cur, waiting, failed := r.queueIDs()
			if next := append([]string{cur}, waiting...); len(failed) != 0 || strings.Join(next, ",") != "2,3" && strings.Join(next, ",") != ",2,3" {
				t.Fatalf("under way %q, waiting %v, failed %v", cur, waiting, failed)
			}
			f.set(func(f *fakeYandex) { f.songStatus = nil })
			waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
		})
	}
}

// Songs that each fail at once don't make the queue file be written more than once per writeEvery.
func TestQueueFastFailuresWriteSlowly(t *testing.T) {
	var mu sync.Mutex
	var writes []time.Time
	writeQueue = func(path string, b []byte) error {
		mu.Lock()
		writes = append(writes, time.Now())
		mu.Unlock()
		return q2.WriteFile(path, b)
	}
	t.Cleanup(func() { writeQueue = q2.WriteFile })
	f := newFakeYandex(t)
	refused := map[string]int{}
	for i := 1; i <= 10; i++ {
		refused[fmt.Sprint(i)] = 404
	}
	f.set(func(f *fakeYandex) { f.chartSize = 10; f.songStatus = refused })
	r := saveRig(t, f, nil)
	waitFor(t, "the chart", func() bool { s, msg, _ := ask(t, r.sock, "tracks", "chart"); return s == "ok" && msg != "refresh" })
	ask(t, r.sock, "save", "chart")
	waitFor(t, "ten failed", func() bool { _, _, failed := r.queueIDs(); return len(failed) == 10 })
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	got := append([]time.Time(nil), writes...)
	mu.Unlock()
	if len(got) < 10 {
		t.Fatalf("only %d writes: each song start is written", len(got))
	}
	for i := 1; i < len(got); i++ {
		if gap := got[i].Sub(got[i-1]); gap < writeEvery*9/10 {
			t.Fatalf("writes %d and %d are %v apart", i-1, i, gap)
		}
	}
}

// Songs that each take longer than writeEvery write the queue file once each, as they start: a
// finished song's change waits for the next start instead of being written on its own.
func TestQueueWritesOncePerSong(t *testing.T) {
	var mu sync.Mutex
	var writes []queueFile
	writeQueue = func(path string, b []byte) error {
		var q queueFile
		json.Unmarshal(b, &q)
		mu.Lock()
		writes = append(writes, q)
		mu.Unlock()
		return q2.WriteFile(path, b)
	}
	t.Cleanup(func() { writeQueue = q2.WriteFile })
	f := newFakeYandex(t)
	holds := map[string]chan struct{}{"1": make(chan struct{}), "2": make(chan struct{}), "3": make(chan struct{})}
	f.set(func(f *fakeYandex) { f.songHold = holds })
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "album:100")
	for _, id := range []string{"1", "2", "3"} {
		waitFor(t, "song "+id+" under way", func() bool { cur, _, _ := r.queueIDs(); return cur == id })
		time.Sleep(3 * writeEvery) // the song takes longer than writeEvery
		close(holds[id])
	}
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
	time.Sleep(3 * writeEvery)
	mu.Lock()
	defer mu.Unlock()
	starts, between := 0, 0
	for _, q := range writes {
		switch {
		case q.Current != nil:
			starts++
		case len(q.Waiting) > 0:
			between++ // songs waiting and none under way: only the write of the queueing itself
		}
	}
	if starts != 3 || between > 1 {
		t.Fatalf("%d writes at a song's start, %d between songs", starts, between)
	}
}

// A song saved whole just before the app died, so the queue file still has it under way, is not
// downloaded again at the next start.
func TestQueueSkipsSongAlreadySaved(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, func(r *rig) {
		b, _ := json.Marshal(queueFile{Current: &item{Track: fakeTrack(1)}, Waiting: []item{{Track: fakeTrack(2)}}})
		os.WriteFile(filepath.Join(r.dir, "queue.json"), b, 0o644)
		os.MkdirAll(filepath.Dir(r.albumSong(1)), 0o755)
		os.WriteFile(r.albumSong(1), []byte("saved whole"), 0o644)
	})
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	waitFor(t, "the queue empty", func() bool {
		cur, waiting, failed := r.queueIDs()
		return cur == "" && len(waiting) == 0 && len(failed) == 0
	})
	if f.wasServed("1") {
		t.Fatal("song 1 was downloaded again")
	}
	if b, _ := os.ReadFile(r.albumSong(1)); string(b) != "saved whole" {
		t.Fatalf("song 1's file holds %q", b)
	}
}

// A saved song reaches the card before it is renamed into place, so a power cut can't leave a
// file with its final name and missing contents. A sync that fails is the card's trouble: the
// queue waits, no final file is left, and the song isn't failed.
func TestSavedSongSyncedBeforeRename(t *testing.T) {
	t.Run("synced", func(t *testing.T) {
		var mu sync.Mutex
		var seen []string
		syncFile = func(f *os.File) error {
			final := strings.TrimSuffix(f.Name(), ".part")
			mu.Lock()
			seen = append(seen, fmt.Sprintf("%s part:%v final:%v", filepath.Base(final), strings.HasSuffix(f.Name(), ".part"), exists(final)))
			mu.Unlock()
			return f.Sync()
		}
		t.Cleanup(func() { syncFile = (*os.File).Sync })
		r := saveRig(t, nil, nil)
		ask(t, r.sock, "save", "1#2#album:100")
		waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
		mu.Lock()
		defer mu.Unlock()
		if want := "02 - Song 2 [2].mp3 part:true final:false"; len(seen) != 1 || seen[0] != want {
			t.Fatalf("syncs %q, want %q", seen, want)
		}
	})
	t.Run("sync fails", func(t *testing.T) {
		var fail atomic.Bool
		fail.Store(true)
		syncFile = func(f *os.File) error {
			if fail.Load() {
				return errors.New("input/output error")
			}
			return f.Sync()
		}
		t.Cleanup(func() { syncFile = (*os.File).Sync })
		r := saveRig(t, nil, nil)
		ask(t, r.sock, "save", "1#2#album:100")
		waitFor(t, "stalled", func() bool { return r.stalled() == "card_error" })
		if got := r.files(); len(got) != 0 {
			t.Fatalf("files %v", got)
		}
		if _, _, failed := r.queueIDs(); len(failed) != 0 || r.isSaved("2") {
			t.Fatalf("failed %v, saved %v", failed, r.isSaved("2"))
		}
	})
}

// A playlist whose songs are already queued for another list waits for them: its hook is told once,
// when they are all done, not at once when it is saved.
func TestListWaitsForSongsQueuedByAnother(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"1": hold} })
	r := saveRig(t, f, nil)
	var mu sync.Mutex
	var done []string
	r.d.dl.mu.Lock()
	r.d.dl.onListDone = func(key string) {
		mu.Lock()
		done = append(done, fmt.Sprintf("%s 1:%v 2:%v", key, r.isSaved("1"), r.isSaved("2")))
		mu.Unlock()
	}
	r.d.dl.mu.Unlock()
	calls := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), done...) }
	ask(t, r.sock, "save", "playlist:9:5") // songs 1, 2 and 3
	waitFor(t, "song 1 under way", func() bool { cur, w, _ := r.queueIDs(); return cur == "1" && len(w) == 2 })
	ask(t, r.sock, "save", "playlist:7:3") // songs 1 and 2, both queued already
	time.Sleep(200 * time.Millisecond)
	if got := calls(); len(got) != 0 {
		t.Fatalf("hook told while the songs wait: %q", got)
	}
	close(hold)
	waitFor(t, "both lists done", func() bool { return len(calls()) == 2 })
	time.Sleep(200 * time.Millisecond)
	var mine []string
	for _, c := range calls() {
		if strings.HasPrefix(c, "playlist:7:3 ") {
			mine = append(mine, c)
		}
	}
	if len(mine) != 1 || mine[0] != "playlist:7:3 1:true 2:true" {
		t.Fatalf("hook calls %q", calls())
	}
}

// A playlist's hook is told when its last song is done, but not for a playlist Clear Queue has
// forgotten while its song was under way.
func TestQueueClearedListNotDone(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, nil)
	var mu sync.Mutex
	var done []string
	r.d.dl.mu.Lock()
	r.d.dl.onListDone = func(key string) { mu.Lock(); done = append(done, key); mu.Unlock() }
	r.d.dl.mu.Unlock()
	calls := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(done, ",") }
	ask(t, r.sock, "save", "playlist:7:3")
	waitFor(t, "the playlist done", func() bool { return calls() == "playlist:7:3" })

	hold := make(chan struct{})
	defer close(hold)
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	ask(t, r.sock, "save", "playlist:9:5") // songs 1 and 2 are saved: only 3 is queued
	waitFor(t, "song 3 under way", func() bool { cur, _, _ := r.queueIDs(); return cur == "3" })
	ask(t, r.sock, "clearqueue")
	waitFor(t, "the download stopped", func() bool { return !r.d.dl.downloading() })
	time.Sleep(100 * time.Millisecond)
	if got := calls(); got != "playlist:7:3" {
		t.Fatalf("hook calls %s", got)
	}
}

// While the stream fetches a song, the queue starts none.
func TestQueueGivesWayToStream(t *testing.T) {
	waitStream = 20 * time.Millisecond // set before the start: the queue reads it
	t.Cleanup(func() { waitStream = time.Second })
	f := newFakeYandex(t)
	r := saveRig(t, f, nil)
	r.d.st.setFetching(+1)
	ask(t, r.sock, "save", "album:100")
	time.Sleep(300 * time.Millisecond)
	if cur, waiting, _ := r.queueIDs(); cur != "" || len(waiting) != 3 || f.fileInfoCount() != 0 {
		t.Fatalf("under way %q, waiting %v, %d links asked for", cur, waiting, f.fileInfoCount())
	}
	if !r.d.dl.working() || r.stalled() != "" {
		t.Fatalf("a queue giving way should still be working, not stalled (%q)", r.stalled())
	}
	r.d.st.setFetching(-1)
	waitFor(t, "three songs saved", func() bool { return r.isSaved("1") && r.isSaved("2") && r.isSaved("3") })
}

func TestQueueRemoveRetryClear(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) {
		f.songHold = map[string]chan struct{}{"1": hold, "3": hold}
		f.songStatus = map[string]int{"2": 404}
	})
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "song 1 being written", func() bool { return exists(r.albumSong(1) + ".part") })

	// A waiting song is removed; the one under way is stopped and its file goes.
	if status, msg, _ := ask(t, r.sock, "unqueue", "3"); status != "ok" || msg != "Removed from the queue" {
		t.Fatalf("unqueue 3: %s %q", status, msg)
	}
	if status, _, _ := ask(t, r.sock, "unqueue", "1"); status != "ok" {
		t.Fatalf("unqueue 1: %s", status)
	}
	if status, _, _ := ask(t, r.sock, "unqueue", "1"); status != "unavailable" {
		t.Fatalf("unqueue 1 again: %s", status)
	}
	waitFor(t, "song 2 failed", func() bool { _, _, failed := r.queueIDs(); return len(failed) == 1 })
	waitFor(t, "song 1's file gone", func() bool { return !exists(r.albumSong(1) + ".part") })
	if cur, waiting, failed := r.queueIDs(); cur != "" || len(waiting) != 0 || failed[0] != "2" {
		t.Fatalf("under way %q, waiting %v, failed %v", cur, waiting, failed)
	}
	if r.isSaved("1") || r.isSaved("3") {
		t.Fatal("a removed song was saved")
	}

	// A failed song is tried again.
	f.set(func(f *fakeYandex) { f.songStatus = nil })
	if status, msg, _ := ask(t, r.sock, "retry", "2"); status != "ok" || msg != "Saving to the card" {
		t.Fatalf("retry: %s %q", status, msg)
	}
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	if _, _, failed := r.queueIDs(); len(failed) != 0 {
		t.Fatalf("failed %v", failed)
	}
	if status, _, _ := ask(t, r.sock, "retryall"); status != "unavailable" {
		t.Fatalf("retryall with none failed: %s", status)
	}

	// Two fail, and Retry Failed queues both again.
	f.set(func(f *fakeYandex) { f.songStatus = map[string]int{"1": 404, "3": 404} })
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "two failed", func() bool { _, _, failed := r.queueIDs(); return len(failed) == 2 })
	f.set(func(f *fakeYandex) { f.songStatus = nil })
	if _, msg, _ := ask(t, r.sock, "retryall"); msg != "Saving 2 songs" {
		t.Fatalf("retryall: %q", msg)
	}
	waitFor(t, "song 1 being written", func() bool { return exists(r.albumSong(1) + ".part") })

	// Clear Queue stops the one under way and empties the queue.
	if status, msg, _ := ask(t, r.sock, "clearqueue"); status != "ok" || msg != "Queue cleared" {
		t.Fatalf("clearqueue: %s %q", status, msg)
	}
	waitFor(t, "the queue empty", func() bool {
		cur, waiting, failed := r.queueIDs()
		return cur == "" && len(waiting) == 0 && len(failed) == 0
	})
	waitFor(t, "song 1's file gone", func() bool { return !exists(r.albumSong(1) + ".part") })
	waitFor(t, "the queue file gone", func() bool { return !exists(r.queueFile()) })
	close(hold)
	time.Sleep(100 * time.Millisecond)
	if r.isSaved("1") || r.isSaved("3") {
		t.Fatal("a cleared song was saved")
	}
}

// A thousand songs are queued at once, and the queue file is written at most once a second while
// the queue changes. The app is started with the real writeEvery, not saveRig's short one.
func TestQueueBigList(t *testing.T) {
	var mu sync.Mutex
	var writes []time.Time
	writeQueue = func(path string, b []byte) error {
		mu.Lock()
		writes = append(writes, time.Now())
		mu.Unlock()
		return q2.WriteFile(path, b)
	}
	t.Cleanup(func() { writeQueue = q2.WriteFile })
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.chartSize = 1000; f.cdnHold = hold })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	waitFor(t, "the chart", func() bool { s, msg, _ := ask(t, r.sock, "tracks", "chart"); return s == "ok" && msg != "refresh" })
	began := time.Now()
	if _, msg, _ := ask(t, r.sock, "save", "chart"); msg != "Saving 1000 songs" {
		t.Fatalf("message %q", msg)
	}
	if took := time.Since(began); took > time.Second {
		t.Fatalf("queueing took %v", took)
	}
	waitFor(t, "a song under way", func() bool { cur, _, _ := r.queueIDs(); return cur != "" })
	time.Sleep(1200 * time.Millisecond)
	mu.Lock()
	writes = nil
	mu.Unlock()
	for i := 1000; i > 970; i-- {
		ask(t, r.sock, "unqueue", fmt.Sprint(i))
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(1200 * time.Millisecond)
	mu.Lock()
	got := append([]time.Time(nil), writes...)
	mu.Unlock()
	if len(got) == 0 || len(got) > 3 {
		t.Fatalf("%d writes in %v", len(got), 2700*time.Millisecond)
	}
	for i := 1; i < len(got); i++ {
		if gap := got[i].Sub(got[i-1]); gap < 900*time.Millisecond {
			t.Fatalf("two writes %v apart", gap)
		}
	}
	var q queueFile
	b, _ := os.ReadFile(r.queueFile())
	if err := json.Unmarshal(b, &q); err != nil || q.Current == nil || len(q.Waiting) != 969 {
		t.Fatalf("queue.json: %v, %d waiting", err, len(q.Waiting))
	}
	close(hold)
}

func TestSignOutClearsQueue(t *testing.T) {
	f := newFakeYandex(t)
	r := saveRig(t, f, nil)
	ask(t, r.sock, "save", "0#1#album:100")
	waitFor(t, "song 1 saved", func() bool { return r.isSaved("1") })
	hold := make(chan struct{})
	defer close(hold)
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	ask(t, r.sock, "save", "album:100")
	waitFor(t, "song 2 being written", func() bool { return exists(r.albumSong(2) + ".part") })
	waitFor(t, "the queue file", func() bool { return exists(r.queueFile()) })
	if status, _, _ := ask(t, r.sock, "signout"); status != "ok" {
		t.Fatalf("signout: %s", status)
	}
	if cur, waiting, failed := r.queueIDs(); cur != "" || len(waiting) != 0 || len(failed) != 0 {
		t.Fatalf("under way %q, waiting %v, failed %v", cur, waiting, failed)
	}
	if exists(r.queueFile()) {
		t.Fatal("queue.json is left")
	}
	waitFor(t, "song 2's file gone", func() bool { return !exists(r.albumSong(2) + ".part") })
	time.Sleep(100 * time.Millisecond)
	if !exists(r.albumSong(1)) || exists(r.queueFile()) {
		t.Fatal("a saved song went, or the queue file came back")
	}
}

func TestHoldWhileDownloading(t *testing.T) {
	t.Run("hold", func(t *testing.T) {
		f := newFakeYandex(t)
		hold := make(chan struct{})
		f.set(func(f *fakeYandex) { f.cdnHold = hold })
		r := saveRig(t, f, nil)
		if r.stateFile()["hold"] != "0" {
			t.Fatalf("hold before: %v", r.stateFile())
		}
		ask(t, r.sock, "save", "0#1#album:100")
		waitFor(t, "hold=1", func() bool { return r.stateFile()["hold"] == "1" })
		close(hold)
		waitFor(t, "song 1 saved", func() bool { return r.isSaved("1") })
		waitFor(t, "hold=0", func() bool { return r.stateFile()["hold"] == "0" })
	})
	// The app doesn't stop idle while a song downloads, and does once the queue is done.
	t.Run("idle", func(t *testing.T) {
		idleFor = 300 * time.Millisecond
		t.Cleanup(func() { idleFor = 15 * time.Minute })
		f := newFakeYandex(t)
		hold := make(chan struct{})
		f.set(func(f *fakeYandex) { f.cdnHold = hold })
		r := saveRig(t, f, func(r *rig) {
			b, _ := json.Marshal(queueFile{Waiting: []item{{Track: fakeTrack(1)}}})
			os.WriteFile(filepath.Join(r.dir, "queue.json"), b, 0o644)
		})
		time.Sleep(time.Second)
		select {
		case <-r.done:
			t.Fatal("stopped idle while a song downloads")
		default:
		}
		close(hold)
		r.waitDone(t, "idle once the song is saved")
		if !r.isSaved("1") {
			t.Fatal("song 1 not saved")
		}
	})
}

// booksRoot is the "Audiobooks" folder beside the app's own.
func (r *rig) booksRoot() string { return filepath.Join(filepath.Dir(r.dir), "Audiobooks") }

// fakeBook is the fake's audiobook 900, "Book" read by Narrator, with chapters 901 to 903.
func fakeBook(t *testing.T, r *rig) yandex.Book {
	t.Helper()
	b, err := r.d.client(fakeToken).Book(context.Background(), "900")
	if err != nil || len(b.Chapters) != 3 {
		t.Fatalf("book %+v, %v", b, err)
	}
	return b
}

// fakeBookRef is how the fake book's chapters are marked in the queue.
var fakeBookRef = bookRef{ID: "900", Title: "Book", Dir: "Book (Narrator)"}

// chapterFile is where the fake book's chapter n is saved.
func (r *rig) chapterFile(n int) string {
	return filepath.Join(r.booksRoot(), "Book (Narrator)", fmt.Sprintf("%03d - Part %d [%d].mp3", n, n, 900+n))
}

// queueEmpty is whether nothing is under way, waiting or failed.
func (r *rig) queueEmpty() bool {
	cur, waiting, failed := r.queueIDs()
	return cur == "" && len(waiting) == 0 && len(failed) == 0
}

// The chapters of a book are saved into its folder under Audiobooks, at High quality whatever the
// Quality setting, tagged as an audiobook, and the Library isn't asked to update for them.
func TestChaptersSave(t *testing.T) {
	f := newFakeYandex(t)
	r := libRig(t, f, "library", func(r *rig) { writeQuality(r.dir, "lossless") })
	b := fakeBook(t, r)
	if n, queued := r.d.dl.addChapters(b.Chapters, fakeBookRef); n != 3 || queued != 0 {
		t.Fatalf("queued %d, already %d", n, queued)
	}
	waitFor(t, "three chapters saved", func() bool { return r.isSaved("901") && r.isSaved("902") && r.isSaved("903") })
	waitFor(t, "the queue empty", r.queueEmpty)
	for n := 1; n <= 3; n++ {
		if !exists(r.chapterFile(n)) {
			t.Errorf("chapter %d is not at %s", n, r.chapterFile(n))
		}
	}
	if p, _ := r.d.saved.path("902"); p != r.chapterFile(2) {
		t.Errorf("chapter 902 indexed at %s", p)
	}
	if got := r.files(); len(got) != 0 {
		t.Errorf("files under Yandex Music: %v", got)
	}
	tag := openSong(t, r.chapterFile(1))
	defer tag.Close()
	if tag.Title() != "Part 1" || tag.Album() != "Book" || tag.Artist() != "Narrator" || tag.Genre() != "Audiobook" {
		t.Errorf("tags %q %q %q %q", tag.Title(), tag.Album(), tag.Artist(), tag.Genre())
	}
	if tf := tag.GetTextFrame(tag.CommonID("Track number/Position in set")); tf.Text != "1" {
		t.Errorf("track %q", tf.Text)
	}
	if tf := tag.GetTextFrame("TPE2"); tf.Text != "Narrator" {
		t.Errorf("album artist %q", tf.Text)
	}
	if tag.Year() != "" {
		t.Errorf("year %q", tag.Year())
	}
	f.mu.Lock()
	qualities := append([]string(nil), f.qualities...)
	f.mu.Unlock()
	if strings.Join(qualities, ",") != "hq,hq,hq" {
		t.Errorf("qualities asked %v", qualities)
	}
	time.Sleep(300 * time.Millisecond) // the library looks every 50 ms
	if exists(r.libraryRequest()) {
		t.Errorf("Update Library was asked for chapters: %q", r.requestLines())
	}
}

// A chapter already on the card is left out, and one already queued is counted as queued.
func TestChaptersSkipSavedAndQueued(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	defer close(hold)
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	r := saveRig(t, f, func(r *rig) {
		p := r.chapterFile(1)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("saved before"), 0o644)
	})
	b := fakeBook(t, r)
	song := fakeTrack(1)
	song.Available = true
	r.d.dl.add([]yandex.Track{song}, "", "", nil)
	r.d.dl.addChapters(b.Chapters[1:2], fakeBookRef)
	waitFor(t, "song 1 under way, chapter 902 waiting", func() bool {
		cur, waiting, _ := r.queueIDs()
		return cur == "1" && strings.Join(waiting, ",") == "902"
	})
	if n, queued := r.d.dl.addChapters(b.Chapters, fakeBookRef); n != 1 || queued != 1 {
		t.Fatalf("queued %d, already %d", n, queued)
	}
	if _, waiting, _ := r.queueIDs(); strings.Join(waiting, ",") != "902,903" {
		t.Fatalf("waiting %v", waiting)
	}
}

// Songs and chapters wait in the one queue, each saved to its own folder; the saved song still has
// the Library asked to add it.
func TestSongsAndChaptersShareTheQueue(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.cdnHold = hold })
	r := libRig(t, f, "library")
	b := fakeBook(t, r)
	ask(t, r.sock, "save", "1#2#album:100")
	waitFor(t, "song 2 under way", func() bool { cur, _, _ := r.queueIDs(); return cur == "2" })
	r.d.dl.addChapters(b.Chapters[:1], fakeBookRef)
	close(hold)
	waitFor(t, "the song and the chapter saved", func() bool { return r.isSaved("2") && r.isSaved("901") })
	if p, _ := r.d.saved.path("2"); p != r.albumSong(2) {
		t.Errorf("song at %s", p)
	}
	if p, _ := r.d.saved.path("901"); p != r.chapterFile(1) {
		t.Errorf("chapter at %s", p)
	}
	waitFor(t, "the request", func() bool { l := r.requestLines(); return len(l) == 2 && l[1] == "scan" })
}

// A chapter Yandex sends in a format other than MP3 fails and leaves nothing behind: its book's
// folder goes, while the user's own files and the Audiobooks folder stay.
func TestChapterFailureLeavesRoot(t *testing.T) {
	for _, mine := range []bool{true, false} {
		t.Run(fmt.Sprintf("user's files %v", mine), func(t *testing.T) {
			f := newFakeYandex(t)
			f.set(func(f *fakeYandex) { f.bookCodec = "flac" })
			own := ""
			r := saveRig(t, f, func(r *rig) {
				if mine {
					own = filepath.Join(r.booksRoot(), "Mine", "01.mp3")
					os.MkdirAll(filepath.Dir(own), 0o755)
					os.WriteFile(own, []byte("the user's own"), 0o644)
				}
			})
			b := fakeBook(t, r)
			r.d.dl.addChapters(b.Chapters[:1], fakeBookRef)
			waitFor(t, "chapter 901 failed", func() bool {
				cur, waiting, failed := r.queueIDs()
				return cur == "" && len(waiting) == 0 && strings.Join(failed, ",") == "901"
			})
			_, _, _, _, failed, _ := r.d.dl.snapshot()
			if want := r.d.language().t("fail_other"); failed[0].Err != want {
				t.Errorf("reason %q, want %q", failed[0].Err, want)
			}
			if r.isSaved("901") {
				t.Error("the chapter is indexed")
			}
			if exists(filepath.Join(r.booksRoot(), "Book (Narrator)")) {
				t.Error("the book's folder is left")
			}
			if fi, err := os.Stat(r.booksRoot()); err != nil || !fi.IsDir() {
				t.Fatalf("the Audiobooks folder went: %v", err)
			}
			entries, _ := os.ReadDir(r.booksRoot())
			if mine {
				if b, _ := os.ReadFile(own); string(b) != "the user's own" || len(entries) != 1 {
					t.Errorf("the user's file holds %q, Audiobooks has %d entries", b, len(entries))
				}
			} else if len(entries) != 0 {
				t.Errorf("Audiobooks holds %d entries", len(entries))
			}
			if !exists(filepath.Dir(r.booksRoot())) {
				t.Error("the card's folder went")
			}

			// Tried again, the chapter is still one: it goes into the book's folder.
			f.set(func(f *fakeYandex) { f.bookCodec = "" })
			r.d.dl.retry("901")
			waitFor(t, "chapter 901 saved", func() bool { return r.isSaved("901") })
			if p, _ := r.d.saved.path("901"); p != r.chapterFile(1) {
				t.Errorf("chapter 901 at %s", p)
			}
		})
	}
}

// A chapter waiting in the queue file when the app starts is still a chapter: it is saved into its
// book's folder under Audiobooks, not under Yandex Music.
func TestQueuedChapterAfterRestart(t *testing.T) {
	ch := yandex.Track{ID: "902", AlbumID: "900", Title: "Part 2", Album: "Book", Artists: []string{"Narrator"},
		Number: 2, Available: true, Duration: time.Minute}
	r := saveRig(t, nil, func(r *rig) {
		b, err := json.Marshal(queueFile{Waiting: []item{{Track: ch, Book: &fakeBookRef}}})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"book":{"id":"900"`) {
			t.Fatalf("queue file %s", b)
		}
		os.WriteFile(filepath.Join(r.dir, "queue.json"), b, 0o644)
	})
	waitFor(t, "chapter 902 saved", func() bool { return r.isSaved("902") })
	if p, _ := r.d.saved.path("902"); p != r.chapterFile(2) {
		t.Errorf("chapter 902 at %s, want %s", p, r.chapterFile(2))
	}
	if got := r.files(); len(got) != 0 {
		t.Errorf("files under Yandex Music: %v", got)
	}
}

// A queue file written before chapters existed loads: its song is saved as before, and the queue
// written back has no book in it.
func TestOldQueueLoads(t *testing.T) {
	f := newFakeYandex(t)
	hold := make(chan struct{})
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"1": hold} })
	song := fakeTrack(1)
	song.Available = true
	r := saveRig(t, f, func(r *rig) {
		track, _ := json.Marshal(song)
		old := `{"waiting":[{"track":` + string(track) + `,"list":"","err":"","tries":0}],"failed":[],"lists":{}}`
		os.WriteFile(filepath.Join(r.dir, "queue.json"), []byte(old), 0o644)
	})
	waitFor(t, "song 1 under way", func() bool { cur, _, _ := r.queueIDs(); return cur == "1" })
	waitFor(t, "the queue written back", func() bool { return strings.Contains(readFile(r.queueFile()), `"current"`) })
	if q := readFile(r.queueFile()); strings.Contains(q, `"book"`) {
		t.Errorf("queue file %s", q)
	}
	close(hold)
	waitFor(t, "song 1 saved", func() bool { return r.isSaved("1") })
	if p, _ := r.d.saved.path("1"); !strings.HasPrefix(p, r.savedRoot()+string(filepath.Separator)) {
		t.Errorf("song 1 at %s", p)
	}
}
