package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a test clock for My Wave's reports: it moves only when told.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func useClock(t *testing.T) *clock {
	c := &clock{t: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)}
	now = c.now
	t.Cleanup(func() { now = time.Now })
	return c
}

func hasReport(f *fakeYandex, want string) func() bool {
	return func() bool {
		for _, r := range f.reports() {
			if r == want {
				return true
			}
		}
		return false
	}
}

func TestWaveRowStarts(t *testing.T) {
	r := streamRig(t, nil)
	status, msg, _ := ask(t, r.sock, "wave")
	if status != "ok" || msg != "Starting My Wave…" {
		t.Fatalf("status %s msg %q", status, msg)
	}
	waitFor(t, "the first song", func() bool { return r.hasSong("001 - Song 1 [1].mp3") })
	waitFor(t, "radioStarted", hasReport(r.f, "radioStarted"))
	_, _, rows := ask(t, r.sock, "menu")
	if rows[1][0] != "action" || rows[1][1] != "wave" || rows[1][2] != "My Wave" || rows[1][3] != "Playing" {
		t.Fatalf("My Wave row %q", rows[1])
	}
}

func TestWaveReports(t *testing.T) {
	c := useClock(t)
	r := streamRig(t, nil)
	ask(t, r.sock, "wave")
	r.play(t, 0)
	waitFor(t, "trackStarted 1", hasReport(r.f, "trackStarted 1:100"))
	c.add(179 * time.Second)
	r.play(t, 1)
	waitFor(t, "trackFinished 1", hasReport(r.f, "trackFinished 1:100 180"))
	waitFor(t, "trackStarted 2", hasReport(r.f, "trackStarted 2:100"))
	c.add(30 * time.Second)
	r.play(t, 2)
	waitFor(t, "skip 2", hasReport(r.f, "skip 2:100 30"))
	waitFor(t, "trackStarted 3", hasReport(r.f, "trackStarted 3:100"))
}

// Going back with Previous is not a skip or a finish: only the song that starts is reported.
func TestPreviousNotReported(t *testing.T) {
	c := useClock(t)
	r := streamRig(t, nil)
	ask(t, r.sock, "wave")
	r.play(t, 0)
	c.add(10 * time.Second)
	r.play(t, 1)
	c.add(10 * time.Second)
	r.play(t, 2)
	waitFor(t, "trackStarted 3", hasReport(r.f, "trackStarted 3:100"))
	before := len(r.f.reports())
	c.add(10 * time.Second)
	r.play(t, 1)
	waitFor(t, "trackStarted 2 again", func() bool { return len(r.f.reports()) > before })
	time.Sleep(100 * time.Millisecond)
	if got := r.f.reports()[before:]; len(got) != 1 || got[0] != "trackStarted 2:100" {
		t.Fatalf("after Previous: %v", got)
	}
}

func TestWaveFetchesMoreBatches(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "wave")
	for i := 0; i <= 4; i++ {
		r.play(t, i)
	}
	waitFor(t, "song 4", func() bool { return r.hasSong("004 - Song 4 [4]") })
	r.f.mu.Lock()
	queues := append([]string(nil), r.f.waveQueues...)
	r.f.mu.Unlock()
	if len(queues) == 0 || queues[0] != "1:100,2:100,3:100" {
		t.Fatalf("queues %v", queues)
	}
}

func TestWaveUnknownSession(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unknownNext = true })
	r := streamRig(t, f)
	ask(t, r.sock, "wave")
	for i := 0; i <= 2; i++ {
		r.play(t, i)
	}
	waitFor(t, "song 4 after a new session", func() bool { return r.hasSong("004 - ") })
	f.mu.Lock()
	sessions := f.waveSessions
	f.mu.Unlock()
	if sessions != 2 {
		t.Fatalf("sessions %d", sessions)
	}
}

func TestQualityRow(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "settings")
	if !strings.Contains(shape(rows), "action quality Quality: Lossless (FLAC)") {
		t.Fatalf("rows %s", shape(rows))
	}
	if _, msg, _ := ask(t, r.sock, "quality"); msg != "Quality: High (MP3 320)" {
		t.Fatalf("msg %q", msg)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "quality")); strings.TrimSpace(string(b)) != "high" {
		t.Fatalf("file %q", b)
	}
	ask(t, r.sock, "wave")
	waitFor(t, "a song", func() bool { return r.hasSong("001 - ") })
	r.f.mu.Lock()
	q := r.f.qualities[0]
	r.f.mu.Unlock()
	if q != "hq" {
		t.Fatalf("asked quality %s", q)
	}
}

// A song that failed leaves a gap: the song played next across it still counts as the following one.
func TestGapFinishReport(t *testing.T) {
	c := useClock(t)
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.songStatus = map[string]int{"2": 404} })
	r := streamRig(t, f)
	ask(t, r.sock, "wave")
	r.play(t, 0)
	waitFor(t, "trackStarted 1", hasReport(r.f, "trackStarted 1:100"))
	c.add(180 * time.Second)
	r.play(t, 2)
	waitFor(t, "trackFinished 1", hasReport(r.f, "trackFinished 1:100 180"))
	waitFor(t, "trackStarted 3", hasReport(r.f, "trackStarted 3:100"))
}
