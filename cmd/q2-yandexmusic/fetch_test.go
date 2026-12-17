package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/tags"
)

// fetchSong tells progress how many bytes have arrived of how many, ending with all of them, and
// leaves a tagged file at part + ".mp3.part".
func TestFetchSongProgress(t *testing.T) {
	r := streamRig(t, nil)
	part := filepath.Join(t.TempDir(), "song")
	var mu sync.Mutex
	var dones, totals []int64
	progress := func(done, total int64) {
		mu.Lock()
		dones, totals = append(dones, done), append(totals, total)
		mu.Unlock()
	}
	info := tags.Info{Title: "Song 1", Artist: "Artist", Album: "Album", Track: 1}
	ext, err := fetchSong(context.Background(), r.d.client(r.d.readToken()), fakeTrack(1), "hq", info, part, progress)
	if err != nil || ext != "mp3" {
		t.Fatalf("ext %q, err %v", ext, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(dones) == 0 {
		t.Fatal("progress was never called")
	}
	for i := range dones {
		if totals[i] != 4000 || (i > 0 && dones[i] < dones[i-1]) {
			t.Fatalf("call %d: %d of %d, after %v", i, dones[i], totals[i], dones[:i])
		}
	}
	if dones[len(dones)-1] != 4000 {
		t.Fatalf("the last call said %d of 4000", dones[len(dones)-1])
	}
	tag := openSong(t, part+".mp3.part")
	defer tag.Close()
	if tag.Title() != "Song 1" || tag.Artist() != "Artist" || len(tag.GetFrames(tag.CommonID("Attached picture"))) != 1 {
		t.Fatalf("tags %q %q", tag.Title(), tag.Artist())
	}
}

// A song fetched under a cancelled context leaves no file, and a nil progress is allowed.
func TestFetchSongCancelled(t *testing.T) {
	r := streamRig(t, nil)
	part := filepath.Join(t.TempDir(), "song")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fetchSong(ctx, r.d.client(r.d.readToken()), fakeTrack(1), "hq", tags.Info{Title: "Song 1", Artist: "Artist", Album: "Album", Track: 1}, part, nil); err == nil {
		t.Fatal("no error")
	}
	if left, _ := filepath.Glob(part + "*"); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	if _, err := os.Stat(part + ".mp3.part"); err == nil {
		t.Fatal("part file left")
	}
}

// A counter reports at most once per progressEvery while bytes pour in, and finish adds the last
// call with everything counted; an unknown size is reported as 0.
func TestCounterThrottles(t *testing.T) {
	var calls [][2]int64
	c := &counter{w: io.Discard, progress: func(done, total int64) { calls = append(calls, [2]int64{done, total}) }}
	c.setTotal(-1)
	for i := 0; i < 1000; i++ {
		c.Write(make([]byte, 10))
	}
	c.finish()
	if len(calls) < 2 || len(calls) > 1+int(time.Second/progressEvery) {
		t.Fatalf("%d calls", len(calls))
	}
	if last := calls[len(calls)-1]; last != [2]int64{10000, 0} {
		t.Fatalf("last call %v", last)
	}
}
