package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ozbytes/q2-yandexmusic/internal/mp4flac"
	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/tags"
	"github.com/ozbytes/q2-yandexmusic/internal/tlsroots"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// Songs reach the Q2 the way q2-deezer's Stream mode sends them (its cmd/q2-deezer/stream.go): the
// app fetches them in play order into a session folder, .yandexmusic/stream/<seq>/ ("001 - Title
// [id].mp3", tagged), and names that folder in /tmp/q2-yandexmusic.play ("<seq> <folder>"). Q2 Pod
// (q2-pod's patch/addon.c) plays the folder from its first song once one is there, adds each song
// that comes after to the end of its queue, and leaves the path of the one playing in
// /tmp/q2-yandexmusic.playing. A session keeps streamAhead songs fetched past that one, deletes the
// ones more than streamBehind before it, and reports each change of song (onMove), from which My
// Wave learns what was skipped or finished. .yandexmusic is hidden, so Q2 Pod's library scan never
// takes in streamed songs.

const (
	// ponytail: a session ends after streamMax songs (about two days of My Wave), as the names have
	// three digits; starting a fresh folder then, without cutting the playing song, would lift it.
	streamMax    = 999
	streamAhead  = 3 // songs fetched past the one playing
	streamBehind = 5 // songs kept before it, for Previous
	fetchTries   = 5 // tries for a song whose download fails for the network
	failsInARow  = 3 // songs passed over in a row before each next one waits retryEvery
	atOnce       = 2 // songs downloading at once
)

// Timings, which tests shorten.
var (
	streamIdle = time.Hour       // a session ends when the Q2 stays on one song (or elsewhere) this long
	pollEvery  = time.Second     // how often .playing is read
	retryEvery = 5 * time.Second // the wait before trying a song again after a network failure
	coverWait  = 5 * time.Second // a cover taking longer is left out
	coverMax   = int64(1 << 20)  // a cover bigger than this is left out
	// Lyrics come alongside the cover: their request gives up after lyricsWait, and once the cover
	// is in a song waits at most lyricsGrace more for them before it goes without.
	lyricsWait  = 5 * time.Second
	lyricsGrace = time.Second
	now         = tlsroots.Now // the clock My Wave's reports are timed by: right on an unset Q2 clock
)

// errEndOfList is a songSource having no more songs: the session ends, its songs still playing.
var errEndOfList = errors.New("no more songs")

// songSource hands a session its songs in play order: My Wave, and later a list's songs.
type songSource interface {
	next(ctx context.Context) (yandex.Track, error)
}

type streamer struct {
	d             *daemon
	root          string // .yandexmusic/stream on the card
	play, playing string // the files shared with Q2 Pod

	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}        // closed when the session's goroutines have ended
	fetching int                  // songs downloading: the Q2 is kept awake
	pos      int                  // the playing song's place in the session, -1 for none
	tracks   map[int]yandex.Track // the session's songs by place

	// The folder Q2 Pod plays. A skip (Dislike) moves the session to a new folder: its songs are
	// numbered from 001 again, the song at place base being 001. Places themselves run on.
	dir      string
	seq      int64
	base     int
	gen      int  // counts folders, so watch knows a skip happened
	needPlay bool // .play waits for the folder's first song
}

func newStreamer(d *daemon, root, play, playing string) *streamer {
	return &streamer{d: d, root: root, play: play, playing: playing, pos: -1}
}

// start plays src's songs in a new session, which replaces the one before (stopped first). onMove,
// when set, is told each change of the playing song by place (from is -1 for the first).
func (s *streamer) start(src songSource, onMove func(from, to int, at time.Time)) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	prev := s.done
	s.cancel, s.done = cancel, done
	s.mu.Unlock()
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		seq := now().UnixMilli()
		s.run(ctx, cancel, filepath.Join(s.root, strconv.FormatInt(seq, 10)), seq, src, onMove)
	}()
}

// stop ends the session and waits for it; Q2 Pod's files go with it.
func (s *streamer) stop() {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	s.forget()
	os.Remove(s.play)
	os.Remove(s.playing)
}

// active is whether a session is fetching or waiting to.
func (s *streamer) active() bool {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		return false
	default:
		return true
	}
}

// busy is whether a song is downloading.
func (s *streamer) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fetching > 0
}

// trackByID is the session's song with Yandex id id, and its place.
func (s *streamer) trackByID(id string) (yandex.Track, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p, t := range s.tracks {
		if t.ID == id {
			return t, p, true
		}
	}
	return yandex.Track{}, -1, false
}

// trackAt is the session's song at place i.
func (s *streamer) trackAt(i int) (yandex.Track, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tracks[i]
	return t, ok
}

// nextPlace is the first place after from that holds a song: the song that follows from's, across
// the gap a failed song leaves.
func (s *streamer) nextPlace(from int) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := -1
	for p := range s.tracks {
		if p > from && (next < 0 || p < next) {
			next = p
		}
	}
	return next, next >= 0
}

func (s *streamer) setFetching(delta int) {
	s.mu.Lock()
	s.fetching += delta
	s.mu.Unlock()
	s.d.writeState()
}

func (s *streamer) position() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pos
}

// aheadFrom is the place songs are fetched ahead of: the one playing, or before the Q2 plays any
// of the current folder, its first (place base, which a skip moves on).
func (s *streamer) aheadFrom() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(s.pos, s.base)
}

// forget clears what the session knew of its songs, once it has ended: the This Song page and its
// actions then see nothing playing.
func (s *streamer) forget() {
	s.mu.Lock()
	s.pos, s.tracks, s.dir, s.base = -1, map[int]yandex.Track{}, "", 0
	s.mu.Unlock()
}

// shownPosition is the playing song's number in the current folder, less one; -1 for none.
func (s *streamer) shownPosition() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pos < 0 {
		return -1
	}
	return s.pos - s.base
}

// fileName is the name a song at place i takes in the current folder, "" when a skip has left it
// behind (its place is before the folder's first).
func (s *streamer) fileName(i int, t yandex.Track, ext string) string {
	if i < s.base {
		return ""
	}
	return filepath.Join(s.dir, fmt.Sprintf("%03d - %s [%s].%s", i-s.base+1, safeName(t.Title), t.ID, ext))
}

// writePlay names the current folder to Q2 Pod. Called with s.mu held.
func (s *streamer) writePlay() {
	if err := q2.WriteFile(s.play, []byte(strconv.FormatInt(s.seq, 10)+" "+s.dir+"\n")); err != nil {
		log.Printf("stream: %v", err)
	}
	s.needPlay = false
}

// skipFrom moves the session to a new folder starting after place: the songs already fetched
// after it are renamed in, numbered from 001, and the folder is named to Q2 Pod, which plays a new
// folder from its first song at once. With none fetched yet, the next to arrive names it. The old
// folder, with the disliked song and those before it, is deleted.
func (s *streamer) skipFrom(place int) {
	s.mu.Lock()
	old, oldBase := s.dir, s.base
	if old == "" {
		s.mu.Unlock()
		return
	}
	seq := max(now().UnixMilli(), s.seq+1)
	dir := filepath.Join(s.root, strconv.FormatInt(seq, 10))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.mu.Unlock()
		log.Printf("stream: skip: %v", err)
		return
	}
	s.dir, s.seq, s.base, s.pos = dir, seq, place+1, -1
	s.gen++
	var places []int
	for p := range s.tracks {
		if p > place {
			places = append(places, p)
		} else {
			delete(s.tracks, p)
		}
	}
	sort.Ints(places)
	files, _ := os.ReadDir(old)
	moved := 0
	for _, p := range places {
		prefix := fmt.Sprintf("%03d - ", p-oldBase+1)
		for _, f := range files {
			if strings.HasPrefix(f.Name(), prefix) {
				ext := strings.TrimPrefix(filepath.Ext(f.Name()), ".")
				if err := os.Rename(filepath.Join(old, f.Name()), s.fileName(p, s.tracks[p], ext)); err == nil {
					moved++
				}
			}
		}
	}
	s.needPlay = true
	if moved > 0 {
		s.writePlay()
	}
	s.mu.Unlock()
	os.RemoveAll(old)
	log.Printf("stream: skipped to a new folder, %d songs moved", moved)
}

// run is a session: the old sessions' folders deleted, then songs fetched into dir in order, each
// once the Q2 is near enough to it, while watch follows what the Q2 plays.
func (s *streamer) run(ctx context.Context, cancel context.CancelFunc, dir string, seq int64, src songSource,
	onMove func(from, to int, at time.Time)) {
	defer cancel()
	olds, _ := os.ReadDir(s.root)
	for _, o := range olds {
		os.RemoveAll(filepath.Join(s.root, o.Name()))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("stream: %v", err)
		return
	}
	s.mu.Lock()
	s.pos, s.tracks = -1, map[int]yandex.Track{}
	s.dir, s.seq, s.base, s.gen, s.needPlay = dir, seq, 0, 0, true
	s.mu.Unlock()
	watched := make(chan struct{})
	go func() { defer close(watched); s.watch(ctx, cancel, onMove) }()
	defer func() { cancel(); <-watched }()

	// Places are taken in order as songs are asked for, and up to atOnce songs download at once;
	// each is renamed into place only after the place before it is settled, as Q2 Pod adds only
	// songs named after the last one it queued. A song that fails leaves a gap in the numbers.
	var (
		fmu       sync.Mutex
		fails     int  // songs passed over in a row
		committed bool // .play written
		jobs      sync.WaitGroup
	)
	defer jobs.Wait()
	slots := make(chan struct{}, atOnce)
	prev := make(chan struct{})
	close(prev)
	for i := 0; i < streamMax; i++ {
		if !s.near(ctx, i) {
			return
		}
		fmu.Lock()
		backoff := fails >= failsInARow
		fmu.Unlock()
		if backoff { // an endless source would otherwise be drained in a tight loop when every song fails
			select {
			case <-ctx.Done():
				return
			case <-time.After(retryEvery):
			}
		}
		t, err := src.next(ctx)
		for err != nil && !errors.Is(err, errEndOfList) && ctx.Err() == nil {
			log.Printf("stream: next song: %v", err)
			select {
			case <-ctx.Done():
			case <-time.After(retryEvery):
				t, err = src.next(ctx)
			}
		}
		if err != nil || ctx.Err() != nil {
			break
		}
		// Until the first song is ready, songs download one at a time, so the first gets all of
		// the Wi-Fi: a lossless song is about 30 MB, and sharing would make the wait longer.
		fmu.Lock()
		started := committed
		fmu.Unlock()
		if !started {
			select {
			case <-prev:
			case <-ctx.Done():
				return
			}
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		before, mine := prev, make(chan struct{})
		prev = mine
		jobs.Add(1)
		go func(i int, t yandex.Track) {
			defer jobs.Done()
			defer func() { // settle this place only after the one before it
				select {
				case <-before:
				case <-ctx.Done():
				}
				close(mine)
			}()
			part, ext, ok, fatal := s.fetch(ctx, i, t)
			<-slots
			if fatal {
				log.Printf("stream: ending the session")
				cancel()
				return
			}
			if !ok {
				fmu.Lock()
				fails++
				fmu.Unlock()
				return
			}
			select {
			case <-before:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				os.Remove(part)
				return
			}
			// Named and renamed under the lock, so a skip can't move the folder between the two.
			s.mu.Lock()
			final := s.fileName(i, t, ext)
			if final == "" { // left behind by a skip
				s.mu.Unlock()
				os.Remove(part)
				return
			}
			if err := os.Rename(part, final); err != nil {
				s.mu.Unlock()
				log.Printf("stream: %v", err)
				os.Remove(part)
				return
			}
			s.tracks[i] = t
			if s.needPlay {
				s.writePlay()
			}
			s.mu.Unlock()
			fmu.Lock()
			fails = 0
			committed = true
			fmu.Unlock()
		}(i, t)
	}
	<-ctx.Done() // all fetched: watch goes on reporting until the Q2 moves on or the app stops
}

// near waits until the song at place i is at most streamAhead past the one playing (before the Q2
// plays any, past the first); false once the session has ended.
func (s *streamer) near(ctx context.Context, i int) bool {
	for i > s.aheadFrom()+streamAhead {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(pollEvery):
		}
	}
	return ctx.Err() == nil
}

// watch reads .playing every pollEvery while the session lasts: a change of song within dir is
// told to onMove and deletes the songs long played. When the Q2 stays on one song, or plays none of
// dir's, for streamIdle, the session ends.
func (s *streamer) watch(ctx context.Context, cancel context.CancelFunc, onMove func(from, to int, at time.Time)) {
	last, since, gen := -1, now(), 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pollEvery):
		}
		s.mu.Lock()
		dir, base, g := s.dir, s.base, s.gen
		s.mu.Unlock()
		if g != gen { // a skip: the new folder's first song is a new start
			last, since, gen = -1, now(), g
		}
		idx := placeIn(s.readPlaying(), dir)
		if pos := idx + base; idx >= 0 && pos != last {
			s.mu.Lock()
			if s.gen == g {
				s.pos = pos
			}
			s.mu.Unlock()
			if onMove != nil {
				onMove(last, pos, now())
			}
			last, since = pos, now()
			trim(dir, idx)
			continue
		}
		if now().Sub(since) > streamIdle {
			log.Printf("stream: the Q2 stayed on one song or elsewhere; ending the session")
			cancel()
			return
		}
	}
}

func (s *streamer) readPlaying() string {
	b, _ := os.ReadFile(s.playing)
	return strings.TrimSpace(string(b))
}

// placeIn is the number less one (0 the first) of the song at path in dir, -1 when path isn't one
// of dir's.
// Q2 Pod writes forward slashes; the comparison ignores which.
func placeIn(path, dir string) int {
	rest, ok := strings.CutPrefix(filepath.ToSlash(path), filepath.ToSlash(dir)+"/")
	if !ok {
		return -1
	}
	num, _, _ := strings.Cut(rest, " ")
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 {
		return -1
	}
	return n - 1
}

// trim deletes dir's songs more than streamBehind before the one numbered pos+1.
func trim(dir string, pos int) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		num, _, _ := strings.Cut(f.Name(), " ")
		if n, err := strconv.Atoi(num); err == nil && n-1 < pos-streamBehind {
			os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}

// safeName is a song title fit for a FAT card's file name: the characters FAT refuses replaced,
// no dot or space at either end, at most 100 bytes.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.Trim(s, ". ")
	for len(s) > 100 {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	if s == "" {
		s = "Song"
	}
	return s
}

// fetch downloads t, tagged, to part for place i, to be renamed to final: ok when it is there. A
// network failure is tried again every retryEvery, fetchTries times in all. fatal is a failure no
// other song would escape: the sign-in refused, Yandex not serving this region, or the card not
// taking the file.
func (s *streamer) fetch(ctx context.Context, i int, t yandex.Track) (part, ext string, ok, fatal bool) {
	s.setFetching(+1)
	defer s.setFetching(-1)
	name := fmt.Sprintf("%d-%s", i, t.ID)
	if part, ext, ok := s.copySaved(ctx, name, t); ok {
		return part, ext, true, false
	}
	quality := apiQuality(readQuality(s.d.dir, s.d.account().HasPlus))
	for try := 1; ; try++ {
		part, ext, err := s.fetchOnce(ctx, name, i, t, quality)
		if errors.Is(err, mp4flac.ErrLayout) || errors.Is(err, mp4flac.ErrNotFLAC) {
			log.Printf("stream: song %s: %v; fetching it as MP3", t.ID, err)
			quality = "hq"
			part, ext, err = s.fetchOnce(ctx, name, i, t, quality)
		}
		if err == nil {
			return part, ext, true, false
		}
		if ctx.Err() != nil {
			return "", "", false, false
		}
		var we yandex.WriteError
		if errors.Is(err, yandex.ErrUnauthorized) || errors.Is(err, yandex.ErrRegion) || errors.As(err, &we) {
			log.Printf("stream: song %s: %v", t.ID, err)
			return "", "", false, true
		}
		if !yandex.IsNoNetwork(err) || try >= fetchTries {
			log.Printf("stream: passing over song %s: %v", t.ID, err) // never the link: it is signed
			return "", "", false, false
		}
		select {
		case <-ctx.Done():
			return "", "", false, false
		case <-time.After(retryEvery):
		}
	}
}

// fetchOnce downloads t once with fetchSong, into the stream folder, apart from the folder Q2 Pod
// plays: a skip can then move the session to a new folder while a song downloads, and the song is
// named into whichever folder is current.
func (s *streamer) fetchOnce(ctx context.Context, name string, i int, t yandex.Track, quality string) (part, ext string, err error) {
	info := tags.Info{Title: t.Title, Artist: t.ArtistLine(), Album: t.Album, Year: t.Year, Track: i + 1}
	base := filepath.Join(s.root, name)
	ext, err = fetchSong(ctx, s.d.client(s.d.readToken()), t, quality, info, base, nil)
	if err != nil {
		return "", "", err
	}
	return base + "." + ext + ".part", ext, nil
}

// errConverted stops a download whose conversion has ended.
var errConverted = errors.New("conversion ended")

// cardWriter marks write errors as the card's, so a full card isn't taken for a dropped connection.
type cardWriter struct{ f *os.File }

func (w cardWriter) Write(p []byte) (int, error) {
	n, err := w.f.Write(p)
	if err != nil {
		err = yandex.WriteError{Err: err}
	}
	return n, err
}

// limitWriter refuses to grow past max bytes.
type limitWriter struct {
	b   *bytes.Buffer
	max int64
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if int64(w.b.Len()+len(p)) > w.max {
		return 0, yandex.WriteError{Err: errors.New("cover too big")}
	}
	return w.b.Write(p)
}

// copySaved puts the saved copy of t, when it is on the card, into the stream folder as the song's
// part file, keeping its extension: a song saved to the card is not downloaded again. The file is
// streamed across, never read whole. Any failure removes what was written and returns false, so the
// song is fetched as usual; a saved file found missing is forgotten.
func (s *streamer) copySaved(ctx context.Context, name string, t yandex.Track) (part, ext string, ok bool) {
	src, found := s.d.saved.path(t.ID)
	if !found {
		return "", "", false
	}
	in, err := os.Open(src)
	if err != nil {
		if os.IsNotExist(err) {
			s.d.saved.forget(t.ID)
		}
		return "", "", false
	}
	defer in.Close()
	ext = strings.TrimPrefix(filepath.Ext(src), ".")
	part = filepath.Join(s.root, name+"."+ext+".part")
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return "", "", false
	}
	out, err := os.Create(part)
	if err != nil {
		return "", "", false
	}
	_, err = copyCtx(ctx, out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		log.Printf("stream: copying saved song %s: %v; fetching it instead", t.ID, err)
		os.Remove(part)
		return "", "", false
	}
	return part, ext, true
}

// copyCtx copies src to dst until ctx ends: a lossless song is 30 to 100 MB, and pressing another
// song, Stop or Sign Out shouldn't wait for its copy to finish.
func copyCtx(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	return io.Copy(dst, ctxReader{ctx, src})
}

// ctxReader stops reading once ctx ends, as internal/tags' does.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
