package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bogem/id3v2/v2"
	"github.com/go-flac/flacvorbis"
	flac "github.com/go-flac/go-flac"

	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// countSource hands out the fake's songs 1, 2, 3… for as long as it is asked.
type countSource struct {
	mu sync.Mutex
	n  int
}

func (c *countSource) next(ctx context.Context) (yandex.Track, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return fakeTrack(c.n), nil
}

// moves records the session's onMove calls.
type moves struct {
	mu  sync.Mutex
	got []string
}

func (m *moves) add(from, to int, at time.Time) {
	m.mu.Lock()
	m.got = append(m.got, fmt.Sprintf("%d>%d", from, to))
	m.mu.Unlock()
}

func (m *moves) list() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.got...)
}

// streamRig is a signed-in app with fast stream timings.
func streamRig(t *testing.T, f *fakeYandex) *rig {
	t.Helper()
	pollEvery, retryEvery = 20*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { pollEvery, retryEvery, streamIdle = time.Second, 5*time.Second, time.Hour })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	return r
}

// session is the one session folder under stream/, "" while there is none.
func (r *rig) session() string {
	ds, _ := os.ReadDir(filepath.Join(r.dir, "stream"))
	for _, d := range ds {
		if d.IsDir() {
			return filepath.Join(r.dir, "stream", d.Name())
		}
	}
	return ""
}

// songs are the finished song files in the session, by name.
func (r *rig) songs() []string {
	fs, _ := os.ReadDir(r.session())
	var out []string
	for _, f := range fs {
		if strings.HasSuffix(f.Name(), ".mp3") || strings.HasSuffix(f.Name(), ".flac") {
			out = append(out, f.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (r *rig) hasSong(prefix string) bool {
	for _, s := range r.songs() {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// play has the Q2 play the song at position i (0-based), as Q2 Pod writes it to .playing.
func (r *rig) play(t *testing.T, i int) {
	t.Helper()
	prefix := fmt.Sprintf("%03d - ", i+1)
	var name string
	waitFor(t, "song "+prefix, func() bool {
		for _, s := range r.songs() {
			if strings.HasPrefix(s, prefix) {
				name = s
				return true
			}
		}
		return false
	})
	os.WriteFile(r.d.st.playing, []byte(filepath.ToSlash(r.session())+"/"+name+"\n"), 0o644)
	waitFor(t, "the app to see song "+prefix+"playing", func() bool { return r.d.st.shownPosition() == i })
}

func TestStreamFetchesAhead(t *testing.T) {
	r := streamRig(t, nil)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "four songs", func() bool { return len(r.songs()) == 4 })
	time.Sleep(200 * time.Millisecond)
	if got := r.songs(); len(got) != 4 || got[0] != "001 - Song 1 [1].mp3" || got[3] != "004 - Song 4 [4].mp3" {
		t.Fatalf("songs %v", got)
	}
	b, _ := os.ReadFile(r.d.st.play)
	if seq, dir, ok := strings.Cut(strings.TrimSpace(string(b)), " "); !ok || seq == "" || dir != r.session() {
		t.Fatalf(".play %q, session %s", b, r.session())
	}
}

func TestStreamFollowsPlaying(t *testing.T) {
	r := streamRig(t, nil)
	m := &moves{}
	r.d.st.start(&countSource{}, m.add)
	r.play(t, 0)
	r.play(t, 1)
	waitFor(t, "song 5", func() bool { return r.hasSong("005 - ") })
	for i := 2; i <= 7; i++ {
		r.play(t, i)
	}
	waitFor(t, "song 11", func() bool { return r.hasSong("011 - ") })
	waitFor(t, "songs 1 and 2 deleted", func() bool { return !r.hasSong("001 - ") && !r.hasSong("002 - ") })
	if !r.hasSong("003 - ") {
		t.Fatal("song 3 deleted too early")
	}
	if got := strings.Join(m.list(), " "); !strings.HasPrefix(got, "-1>0 0>1 1>2") {
		t.Fatalf("moves %s", got)
	}
}

func TestStreamFilesTagged(t *testing.T) {
	r := streamRig(t, nil)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "song 1", func() bool { return r.hasSong("001 - ") })
	tag := openSong(t, filepath.Join(r.session(), "001 - Song 1 [1].mp3"))
	defer tag.Close()
	if tag.Title() != "Song 1" || tag.Artist() != "Artist" || tag.Album() != "Album" ||
		len(tag.GetFrames(tag.CommonID("Attached picture"))) != 1 {
		t.Fatalf("tags %q %q %q", tag.Title(), tag.Artist(), tag.Album())
	}
	if tf := tag.GetTextFrame(tag.CommonID("Track number/Position in set")); tf.Text != "1" {
		t.Fatalf("track %q", tf.Text)
	}
	b, _ := os.ReadFile(filepath.Join(r.session(), "001 - Song 1 [1].mp3"))
	if len(b) < 4000 || !bytes.Equal(b[len(b)-4000:], make([]byte, 4000)) {
		t.Fatalf("the audio after the tag isn't the 4,000 bytes sent (file %d bytes)", len(b))
	}
}

// A cover that never comes doesn't hold the song up: it is written without one.
func TestCoverTimeout(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	defer close(gate)
	f.set(func(f *fakeYandex) { f.coverHold = gate })
	coverWait = 300 * time.Millisecond
	defer func() { coverWait = 5 * time.Second }()
	r := streamRig(t, f)
	start := time.Now()
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "song 1", func() bool { return r.hasSong("001 - ") })
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %v", d)
	}
	tag := openSong(t, filepath.Join(r.session(), "001 - Song 1 [1].mp3"))
	defer tag.Close()
	if tag.Title() != "Song 1" || len(tag.GetFrames(tag.CommonID("Attached picture"))) != 0 {
		t.Fatalf("title %q", tag.Title())
	}
}

// A song whose download keeps failing is passed over after five tries; the next takes its number.
func TestFetchRetriesThenSkips(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.songFails = map[string]int{"1": 5} })
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "three songs", func() bool { return len(r.songs()) == 3 }) // the gap takes a place ahead
	// Song 1 took place 1 and failed; song 2, fetched alongside, keeps place 2: a gap is fine.
	if got := r.songs(); got[0] != "002 - Song 2 [2].mp3" {
		t.Fatalf("songs %v", got)
	}
	if !r.d.st.active() {
		t.Fatal("the session ended")
	}
}

// While the Q2 plays something else, nothing more is fetched and nothing reported; after
// streamIdle the session ends.
func TestOtherMusicNoReports(t *testing.T) {
	r := streamRig(t, nil)
	m := &moves{}
	r.d.st.start(&countSource{}, m.add)
	waitFor(t, "four songs", func() bool { return len(r.songs()) == 4 })
	os.WriteFile(r.d.st.playing, []byte("/mnt/mmc/Music/Other.flac\n"), 0o644)
	time.Sleep(300 * time.Millisecond)
	if len(r.songs()) != 4 || len(m.list()) != 0 {
		t.Fatalf("songs %v moves %v", r.songs(), m.list())
	}
	streamIdle = 300 * time.Millisecond
	waitFor(t, "the session to end", func() bool { return !r.d.st.active() })
}

func TestRestartReplacesSession(t *testing.T) {
	r := streamRig(t, nil)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "song 1", func() bool { return r.hasSong("001 - ") })
	first := r.session()
	time.Sleep(5 * time.Millisecond) // a new millisecond, so a new folder name
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "a new session", func() bool {
		ds, _ := os.ReadDir(filepath.Join(r.dir, "stream"))
		return len(ds) == 1 && r.session() != first && r.hasSong("001 - ")
	})
	waitFor(t, ".play naming the new session", func() bool {
		b, _ := os.ReadFile(r.d.st.play)
		return strings.HasSuffix(strings.TrimSpace(string(b)), r.session())
	})
}

func TestStopMidDownload(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	defer close(gate)
	f.set(func(f *fakeYandex) { f.cdnHold = gate })
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "a download under way", func() bool {
		parts, _ := filepath.Glob(filepath.Join(r.dir, "stream", "*.part"))
		return r.d.st.busy() && len(parts) >= 1
	})
	done := make(chan struct{})
	go func() { r.d.st.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stop didn't return")
	}
	parts, _ := filepath.Glob(filepath.Join(r.dir, "stream", "*.part"))
	_, e1 := os.Stat(r.d.st.play)
	_, e2 := os.Stat(r.d.st.playing)
	if len(parts) != 0 || !os.IsNotExist(e1) || !os.IsNotExist(e2) {
		t.Fatalf("left behind: %v %v %v", parts, e1, e2)
	}
}

func TestHoldWhileFetching(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.cdnHold = gate })
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "hold=1", func() bool { return r.stateFile()["hold"] == "1" })
	close(gate)
	waitFor(t, "four songs and hold=0", func() bool { return len(r.songs()) == 4 && r.stateFile()["hold"] == "0" })
}

func TestIdleStopWaitsForSession(t *testing.T) {
	r := streamRig(t, nil)
	r.d.st.start(&countSource{}, nil)
	idleFor = 300 * time.Millisecond
	defer func() { idleFor = 15 * time.Minute }()
	select {
	case <-r.done:
		t.Fatal("stopped while a session was active")
	case <-time.After(time.Second):
	}
}

// Songs that fail for a reason other than the network (here the file host refusing them) are
// passed over, but not back to back: after a few in a row the session waits retryEvery each time.
func TestFailingSongsBackOff(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.cdnStatus = 404 })
	r := streamRig(t, f)
	retryEvery = 200 * time.Millisecond
	r.d.st.start(&countSource{}, nil)
	time.Sleep(time.Second)
	if n := f.fileInfoCount(); n > 10 {
		t.Fatalf("%d songs tried in a second", n)
	}
}

// Yandex refusing the sign-in ends the session rather than passing over every song.
func TestRefusedSignInEndsSession(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	f.set(func(f *fakeYandex) { f.fileInfoStatus = 401 })
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "the session to end", func() bool { return !r.d.st.active() })
	if n := f.fileInfoCount(); n > 2 {
		t.Fatalf("%d songs tried", n)
	}
}

// A card that can't be written ends the session.
func TestCardErrorEndsSession(t *testing.T) {
	r := streamRig(t, nil)
	os.MkdirAll(filepath.Join(r.dir, "stream"), 0o755)
	r.d.st.root = filepath.Join(r.dir, "token") // a file, so no session folder can be made under it
	os.WriteFile(r.d.st.root, []byte(fakeToken), 0o600)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "the session to end", func() bool { return !r.d.st.active() })
}

func TestSignOutStopsSession(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "wave")
	waitFor(t, "a song", func() bool { return r.hasSong("001 - ") })
	if err := r.d.signOut(); err != nil {
		t.Fatal(err)
	}
	if r.d.st.active() {
		t.Fatal("still playing after signing out")
	}
	if _, err := os.Stat(r.d.st.play); !os.IsNotExist(err) {
		t.Fatalf(".play left: %v", err)
	}
}

// Songs that finish downloading out of order still reach the Q2 in order: Q2 Pod only adds songs
// named after the last one it queued.
func TestCommitInOrder(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.songHold = map[string]chan struct{}{"2": gate} })
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil)
	// Song 1 downloads alone; then songs 2 and 3 together, and 3 finishes first.
	waitFor(t, "song 3 downloaded", func() bool { return f.wasServed("3") })
	time.Sleep(200 * time.Millisecond)
	if r.hasSong("003 - ") {
		t.Fatal("song 3 was handed to the Q2 before song 2")
	}
	close(gate)
	waitFor(t, "songs 2 and 3", func() bool { return r.hasSong("002 - ") && r.hasSong("003 - ") })
}

// Until the first song is ready, one downloads alone, so it gets all of the Wi-Fi; after that two
// download at once, never more.
func TestTwoAtOnce(t *testing.T) {
	f := newFakeYandex(t)
	first := make(chan struct{})
	rest := make(chan struct{})
	f.set(func(f *fakeYandex) {
		f.songHold = map[string]chan struct{}{"1": first, "2": rest, "3": rest, "4": rest}
	})
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil)
	parts := func() int { p, _ := filepath.Glob(filepath.Join(r.dir, "stream", "*.part")); return len(p) }
	waitFor(t, "the first download", func() bool { return parts() == 1 })
	time.Sleep(300 * time.Millisecond)
	if n := parts(); n != 1 {
		t.Fatalf("%d downloads before the first song was ready", n)
	}
	close(first)
	waitFor(t, "song 1, then two downloads", func() bool { return r.hasSong("001 - ") && parts() == 2 })
	time.Sleep(300 * time.Millisecond)
	if n := parts(); n != 2 {
		t.Fatalf("%d downloads at once", n)
	}
	close(rest)
	waitFor(t, "four songs", func() bool { return len(r.songs()) == 4 })
}

// With Plus, a lossless song lands as a plain FLAC, tagged, its frames as Yandex sent them.
func TestStreamLossless(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.lossless = true })
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "song 1 as FLAC", func() bool { return r.hasSong("001 - Song 1 [1].flac") })
	path := filepath.Join(r.session(), "001 - Song 1 [1].flac")
	fl, err := flac.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var title []string
	for _, m := range fl.Meta {
		if m.Type == flac.VorbisComment {
			c, _ := flacvorbis.ParseFromMetaDataBlock(*m)
			title, _ = c.Get("TITLE")
		}
	}
	if len(title) != 1 || title[0] != "Song 1" {
		t.Fatalf("title %v", title)
	}
	b, _ := os.ReadFile(path)
	frames := bytes.Join(fakeFrames, nil)
	if !bytes.HasSuffix(b, frames) {
		t.Fatal("the frames aren't intact")
	}
}

// Stopping while a lossless song is half converted leaves nothing behind and doesn't hang.
func TestStopMidConvert(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	defer close(gate)
	f.set(func(f *fakeYandex) { f.lossless, f.midHold = true, gate })
	r := streamRig(t, f)
	r.d.st.start(&countSource{}, nil)
	waitFor(t, "a conversion under way", func() bool {
		p, _ := filepath.Glob(filepath.Join(r.dir, "stream", "*.part"))
		return len(p) > 0
	})
	done := make(chan struct{})
	go func() { r.d.st.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stop didn't return")
	}
	if p, _ := filepath.Glob(filepath.Join(r.dir, "stream", "*.part")); len(p) != 0 {
		t.Fatalf("left %v", p)
	}
}

// openSong opens a song the streamer has just written, for its tags. Windows' own scanners can hold
// a new file for a moment ("used by another process"), so the open is tried until it works; the Q2
// has none.
func openSong(t *testing.T, path string) *id3v2.Tag {
	t.Helper()
	var tag *id3v2.Tag
	waitFor(t, filepath.Base(path)+" to open", func() bool {
		var err error
		tag, err = id3v2.Open(path, id3v2.Options{Parse: true})
		return err == nil
	})
	return tag
}

// chunks is a reader of n reads of 32 KB, which cancels ctx after its first read.
type chunks struct {
	n, reads int
	cancel   context.CancelFunc
}

func (c *chunks) Read(p []byte) (int, error) {
	if c.reads == c.n {
		return 0, io.EOF
	}
	c.reads++
	c.cancel()
	return min(len(p), 32<<10), nil
}

// A copy of a saved song ends soon after its context does, not once the whole song is copied.
func TestCopyStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := &chunks{n: 1000, cancel: cancel}
	_, err := copyCtx(ctx, io.Discard, src)
	if !errors.Is(err, context.Canceled) || src.reads > 2 {
		t.Fatalf("%d reads of %d, error %v", src.reads, src.n, err)
	}
}

// A copy that is cancelled leaves no part file, and the song is fetched as usual instead.
func TestCopySavedCancelled(t *testing.T) {
	r := saveRig(t, nil, nil)
	ask(t, r.sock, "save", "1#2#album:100")
	waitFor(t, "song 2 saved", func() bool { return r.isSaved("2") })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, ok := r.d.st.copySaved(ctx, "002 - Song 2 [2]", fakeTrack(2)); ok {
		t.Fatal("a cancelled copy was kept")
	}
	if entries, _ := os.ReadDir(r.d.st.root); len(entries) != 0 {
		t.Fatalf("left in the stream folder: %v", entries)
	}
}
