package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/mp4flac"
	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/tags"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// The download queue saves the songs the user asks for to the card, one at a time, into the saved
// folder (saved.go), modelled on q2-deezer's queue (its cmd/q2-deezer/downloads.go). Each song is
// fetched as the stream fetches one (fetchSong), written as ".part" in its album's folder and
// renamed when whole, so the Q2's Library never sees half a song. The queue is kept in
// .yandexmusic/queue.json, so it carries on after the app restarts. What the queue can't help (no
// Wi-Fi, the sign-in, the card lent to USB storage or full) makes it wait and try again; only a
// song's own trouble moves that song to the failed list. Audiobook chapters wait in the same queue,
// each marked with its book, and are saved into the book's folder under "Audiobooks/" instead.

// Package variables, which tests change.
var (
	cardReady  = q2.CardMounted   // whether the card is there, not lent to USB storage
	freeBytes  = q2.FreeBytes     // the card's free space
	writeQueue = q2.WriteFile     // how queue.json is written
	retryIn    = 30 * time.Second // how long a stalled queue waits before it tries again
	waitStream = time.Second      // how often a queue giving way to the stream looks again
	maxTries   = 3                // deaths of the app under way before a song goes to the failed list
	minFree    = int64(200 << 20) // a song isn't started with less room than this on the card
	writeEvery = time.Second      // queue.json is written at most this often while the queue changes
	errNoName  = errors.New("the song's id can't be put in a file name")
	errNotMP3  = errors.New("the chapter didn't come as MP3")
	syncFile   = (*os.File).Sync // how a saved song is made sure to be on the card before its rename
)

// item is a song in the queue. List is the key of the playlist it was first queued from ("" for
// none); which lists wait for a song is told by their own ids (listsHolding), as a song can be in
// several. Book is set for an audiobook's chapter, saved into the book's folder; a queue file from
// before chapters has none, and loads as songs. Err is a failed song's reason in the user's
// language, and Tries how many times the app died while the song was under way (the crash guard).
// ponytail: Err is kept as text in the language of the moment, so a failed song's reason stays in
// that language after the user switches; keeping its text key instead would let it follow.
type item struct {
	Track yandex.Track `json:"track"`
	List  string       `json:"list"`
	Book  *bookRef     `json:"book,omitempty"`
	Err   string       `json:"err"`
	Tries int          `json:"tries"`
}

// bookRef is the book a queued chapter belongs to: its id, its title, which the chapter's tags and
// file name use, and the name of its folder under "Audiobooks/".
type bookRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Dir   string `json:"dir"`
}

// listInfo is a playlist being saved: its name on the Q2 and its songs' ids in Yandex's order.
type listInfo struct {
	Name string   `json:"name"`
	IDs  []string `json:"ids"`
}

// queueFile is queue.json. SavedAny is whether songs were saved that the Library hasn't been asked
// to add yet, so that request isn't lost when the app stops before the queue empties.
type queueFile struct {
	Current  *item               `json:"current,omitempty"`
	Waiting  []item              `json:"waiting"`
	Failed   []item              `json:"failed"`
	Lists    map[string]listInfo `json:"lists"`
	SavedAny bool                `json:"savedAny,omitempty"`
}

type downloads struct {
	d    *daemon
	file string // .yandexmusic/queue.json
	// onListDone is called when a playlist has no song left waiting or under way; onDrained when
	// the queue empties, or stalls, after saving at least one song. Both are set before run starts,
	// or under mu, and are called without the queue's lock, from the queue's goroutine or a page
	// request's.
	onListDone func(key string)
	onDrained  func()
	wake       chan struct{} // pokes run: songs were added, or the sign-in changed
	ended      chan struct{} // closed when run has returned

	mu          sync.Mutex
	cur         *item // the song under way
	done, total int64 // its bytes downloaded, and its size (0 when unknown)
	cancel      context.CancelFunc
	dropped     bool // the song under way was removed from the queue
	waiting     []*item
	failed      []*item
	lists       map[string]listInfo
	stalled     string // the text key of why the queue waits, "" while it doesn't
	away        bool   // the card was found away: the saved folder is read again when it is back
	savedAny    bool   // a song was saved since onDrained was last called
	timer       *time.Timer
	wrote       time.Time
	closed      bool // run has ended and written the queue a last time
	held        bool // writes wait for the next song's start, which writes the whole queue

	wmu sync.Mutex // one write of queue.json at a time: they share its .tmp
}

// newDownloads loads the queue kept in file. A song that was under way when the app died counts one
// more try, and after maxTries goes to the failed list, so one song can't keep the app dying.
func newDownloads(d *daemon, file string) *downloads {
	// A playlist done is written as a playlist on the Q2, and an emptied queue asks Q2 Pod to
	// update its Library (library.go).
	dl := &downloads{d: d, file: file, wake: make(chan struct{}, 1), ended: make(chan struct{}),
		lists: map[string]listInfo{}, onListDone: d.playlistDone, onDrained: d.queueDrained}
	b, err := os.ReadFile(file)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("queue: %v", err)
		}
		return dl
	}
	var q queueFile
	if err := json.Unmarshal(b, &q); err != nil {
		log.Printf("queue: %v", err)
		return dl
	}
	for i := range q.Failed {
		dl.failed = append(dl.failed, &q.Failed[i])
	}
	if c := q.Current; c != nil && c.Track.ID != "" {
		c.Tries++
		if c.Tries >= maxTries {
			log.Printf("queue: song %s was under way each of the last %d times the app stopped; giving up on it", c.Track.ID, c.Tries)
			c.Err = d.language().t("fail_crash")
			dl.failed = append(dl.failed, c)
		} else {
			dl.waiting = append(dl.waiting, c)
		}
	}
	for i := range q.Waiting {
		dl.waiting = append(dl.waiting, &q.Waiting[i])
	}
	for k, l := range q.Lists {
		dl.lists[k] = l
	}
	dl.savedAny = q.SavedAny
	if q.Current != nil {
		dl.writeNow() // the raised try is kept even if the app dies before the song starts again
	}
	return dl
}

// add queues the songs that aren't saved, queued or unavailable, and returns how many it queued and
// how many it left out as already queued. A list being saved as a playlist (list not "") is recorded
// with its name and song order.
func (dl *downloads) add(ts []yandex.Track, list, name string, order []string) (n, queued int) {
	return dl.queue(ts, list, name, order, nil)
}

// addChapters queues a book's chapters as add queues songs, each marked with the book. No list is
// recorded: a book becomes no playlist.
func (dl *downloads) addChapters(ts []yandex.Track, book bookRef) (n, queued int) {
	return dl.queue(ts, "", "", nil, &book)
}

// queue is add, with each new item marked with a copy of book when it is set.
func (dl *downloads) queue(ts []yandex.Track, list, name string, order []string, book *bookRef) (n, queued int) {
	dl.mu.Lock()
	inQueue := map[string]*item{}
	if dl.cur != nil && !dl.dropped {
		inQueue[dl.cur.Track.ID] = dl.cur
	}
	for _, it := range dl.waiting {
		inQueue[it.Track.ID] = it
	}
	for _, t := range ts {
		if it := inQueue[t.ID]; it != nil {
			if it.List == "" {
				it.List = list
			}
			queued++
			continue
		}
		// ponytail: a track saved as a song is skipped here when it is queued as a book's chapter, and
		// the reverse, because the index holds one file per id; the book is then left with a gap in
		// its folder. Keeping songs and chapters in separate indexes would let each be saved in its
		// own place.
		if _, on := dl.d.saved.path(t.ID); on || t.ID == "" || !t.Available {
			continue
		}
		it := &item{Track: t, List: list}
		if book != nil {
			b := *book
			it.Book = &b
		}
		inQueue[t.ID] = it
		dl.failed = without(dl.failed, t.ID)
		dl.waiting = append(dl.waiting, it)
		n++
	}
	if list != "" {
		dl.lists[list] = listInfo{Name: name, IDs: order}
	}
	dl.mu.Unlock()
	if n > 0 || list != "" {
		dl.changed()
	}
	if n > 0 {
		dl.poke()
	}
	dl.finished(list) // a list whose songs were all saved already is done at once
	return n, queued
}

func without(l []*item, id string) []*item {
	var out []*item
	for _, it := range l {
		if it.Track.ID != id {
			out = append(out, it)
		}
	}
	return out
}

// remove takes a song out of the queue: a waiting one, or the one under way, which is stopped and
// its ".part" removed.
func (dl *downloads) remove(id string) bool {
	dl.mu.Lock()
	var gone *item
	for i, it := range dl.waiting {
		if it.Track.ID == id {
			gone = it
			dl.waiting = append(dl.waiting[:i:i], dl.waiting[i+1:]...)
			break
		}
	}
	current := false
	if gone == nil && dl.cur != nil && dl.cur.Track.ID == id && !dl.dropped {
		gone, current, dl.dropped = dl.cur, true, true
		dl.cancel()
	}
	dl.mu.Unlock()
	if gone == nil {
		return false
	}
	dl.changed()
	if !current { // the one under way is finished by run once it has stopped
		dl.finished(dl.listsHolding(id)...)
	}
	return true
}

// retry queues failed songs again: the one with this id, or all of them for "". It returns how many.
func (dl *downloads) retry(id string) int {
	dl.mu.Lock()
	var keep []*item
	n := 0
	for _, it := range dl.failed {
		if id == "" || it.Track.ID == id {
			dl.waiting = append(dl.waiting, &item{Track: it.Track, List: it.List, Book: it.Book})
			n++
		} else {
			keep = append(keep, it)
		}
	}
	dl.failed = keep
	dl.mu.Unlock()
	if n > 0 {
		dl.changed()
		dl.poke()
	}
	return n
}

// clear empties the queue: the waiting and failed songs go, and the one under way is stopped. It
// returns how many songs it took out.
func (dl *downloads) clear() int {
	dl.mu.Lock()
	n := len(dl.waiting) + len(dl.failed)
	dl.waiting, dl.failed, dl.lists, dl.stalled = nil, nil, map[string]listInfo{}, ""
	if dl.cur != nil && !dl.dropped {
		dl.dropped = true
		dl.cancel()
		n++
	}
	dl.mu.Unlock()
	dl.changed()
	dl.finished()
	return n
}

// snapshot is the queue as the Downloads page shows it: the song under way with its bytes
// downloaded and its size (0 when unknown), the waiting and the failed songs, and the text key of
// why the queue waits ("" while it doesn't).
func (dl *downloads) snapshot() (cur *item, done, total int64, waiting, failed []item, stalled string) {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	if dl.cur != nil && !dl.dropped {
		c := *dl.cur
		cur, done, total = &c, dl.done, dl.total
	}
	for _, it := range dl.waiting {
		waiting = append(waiting, *it)
	}
	for _, it := range dl.failed {
		failed = append(failed, *it)
	}
	return cur, done, total, waiting, failed, dl.stalled
}

// queued is the ids of the songs and chapters waiting or under way.
func (dl *downloads) queued() map[string]bool {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	ids := map[string]bool{}
	if dl.cur != nil && !dl.dropped {
		ids[dl.cur.Track.ID] = true
	}
	for _, it := range dl.waiting {
		ids[it.Track.ID] = true
	}
	return ids
}

// list is a copy of the playlist key being saved: its name and its songs' ids in Yandex's order.
func (dl *downloads) list(key string) (listInfo, bool) {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	li, ok := dl.lists[key]
	li.IDs = append([]string(nil), li.IDs...)
	return li, ok
}

// working is whether the queue has something it can do: a song under way, or waiting songs and
// nothing stopping them. A stalled queue doesn't keep the app from stopping when idle; the queue
// file carries the songs over to the next start.
func (dl *downloads) working() bool {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	return dl.cur != nil || len(dl.waiting) > 0 && dl.stalled == ""
}

// downloading is whether a song is under way: the Q2 is kept out of standby.
func (dl *downloads) downloading() bool {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	return dl.cur != nil
}

func (dl *downloads) poke() {
	select {
	case dl.wake <- struct{}{}:
	default:
	}
}

// run saves the waiting songs one after another until ctx ends. A song under way when it ends is
// put back first in the queue, which is written a last time. It first finishes what the last run
// left: lists the queue file has with no song left to save, and songs saved and not yet asked for.
func (dl *downloads) run(ctx context.Context) {
	defer close(dl.ended)
	dl.mu.Lock()
	var keys []string
	for k := range dl.lists {
		keys = append(keys, k)
	}
	dl.mu.Unlock()
	sort.Strings(keys)
	dl.finished(keys...)
	for ctx.Err() == nil {
		wait := dl.next(ctx)
		if wait == 0 {
			continue
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-dl.wake:
		case <-t.C:
		}
		t.Stop()
	}
	dl.mu.Lock()
	dl.closed = true
	dl.mu.Unlock()
	dl.save(true, nil)
}

// next saves the first waiting song, if it can, and returns how long to wait before the next try:
// 0 to go on at once.
func (dl *downloads) next(ctx context.Context) time.Duration {
	dl.mu.Lock()
	empty := len(dl.waiting) == 0
	if empty {
		dl.stalled = ""
	}
	dl.mu.Unlock()
	if empty {
		dl.release()
		return retryIn // add pokes
	}
	if why, wait := dl.blocked(); why != "" || wait > 0 {
		dl.mu.Lock()
		dl.stalled = why
		dl.mu.Unlock()
		dl.stalledAfterSaving(why)
		dl.release()
		if why != "" {
			return retryIn
		}
		return wait
	}
	if dl.skipSaved() {
		return 0
	}
	dl.mu.Lock()
	if len(dl.waiting) == 0 {
		dl.mu.Unlock()
		return 0
	}
	// A song's start writes the whole queue (the crash guard), so songs that fail at once could
	// write it many times a second: a song starts no sooner than writeEvery after the last write.
	// Meanwhile other changes wait for that write instead of being written on their own.
	if wait := writeEvery - time.Since(dl.wrote); wait > 0 {
		dl.held = true
		dl.stopTimer()
		dl.mu.Unlock()
		return wait
	}
	it := dl.waiting[0]
	dl.waiting = dl.waiting[1:]
	one, cancel := context.WithCancel(ctx)
	dl.cur, dl.cancel, dl.dropped, dl.done, dl.total, dl.stalled, dl.held = it, cancel, false, 0, 0, "", false
	// The write just below covers every change so far: a write already timed is called off, and one
	// timed from now on waits writeEvery, so the two never land together.
	dl.stopTimer()
	dl.wrote = time.Now()
	dl.mu.Unlock()
	dl.writeNow() // under way on the card before it starts, so a death of the app counts
	dl.d.writeState()

	path, err := dl.fetch(one, it)
	cancel()
	dl.mu.Lock()
	dropped := dl.dropped
	dl.mu.Unlock()
	stall, reason := "", ""
	switch {
	case err == nil:
		dl.d.saved.add(it.Track.ID, path)
	case dropped, ctx.Err() != nil: // removed, or the app stopping: the song carries on at the next start
	default:
		stall, reason = dl.sort(err)
	}
	dl.mu.Lock()
	dropped = dl.dropped
	dl.cur, dl.cancel, dl.dropped = nil, nil, false
	switch {
	case err == nil:
		dl.savedAny = dl.savedAny || it.Book == nil // a chapter isn't the Library's to add
	case dropped:
	case ctx.Err() != nil || stall != "":
		dl.waiting = append([]*item{it}, dl.waiting...)
		dl.stalled = stall
	default:
		what := "song"
		if it.Book != nil {
			what = "chapter"
		}
		log.Printf("queue: %s %s failed: %v", what, it.Track.ID, err)
		it.Err = reason
		dl.failed = append(dl.failed, it)
	}
	on := ctx.Err() == nil && stall == ""
	held := on && dl.holdForNext()
	dl.mu.Unlock()
	dl.d.writeState()
	dl.stalledAfterSaving(stall)
	if !held {
		dl.changed()
	}
	// A song saved as the app is told to stop still completes its lists: the library's work runs
	// once the queue has ended (runLibrary).
	if on || err == nil {
		dl.finished(dl.listsHolding(it.Track.ID)...)
	}
	if !on {
		return retryIn
	}
	return 0
}

// stalledAfterSaving calls onDrained when the queue stalls (why, a text key) with songs saved since
// it was last called, so a queue that can't go on (the card full, no Wi-Fi) doesn't keep the
// Library from showing what it saved. Not while the card is lent to USB storage: the Library can't
// read it then, and the queue's next stall or drain asks.
func (dl *downloads) stalledAfterSaving(why string) {
	if why == "" || why == "card_away" {
		return
	}
	dl.mu.Lock()
	ask := dl.savedAny
	dl.savedAny = false
	onDrained := dl.onDrained
	dl.mu.Unlock()
	if ask && onDrained != nil {
		onDrained()
	}
}

// holdForNext has the change a song leaving the queue made wait for the next song's start, which
// writes the whole queue, when songs wait; it is whether it did. A queue that empties or stalls
// instead is written in the usual way (release). Called with dl.mu held.
func (dl *downloads) holdForNext() bool {
	if len(dl.waiting) == 0 {
		return false
	}
	dl.held = true
	return true
}

// skipSaved takes the first waiting song off the queue when it is already saved, its file on the
// card, and is whether it did. A song saved whole just before the app died is still in the queue
// file, as no write follows a finished song; it isn't downloaded again.
func (dl *downloads) skipSaved() bool {
	dl.mu.Lock()
	if len(dl.waiting) == 0 {
		dl.mu.Unlock()
		return false
	}
	it := dl.waiting[0]
	dl.mu.Unlock()
	p, ok := dl.d.saved.path(it.Track.ID)
	if !ok {
		return false
	}
	if _, err := os.Stat(p); err != nil {
		return false
	}
	dl.mu.Lock()
	if len(dl.waiting) == 0 || dl.waiting[0] != it { // the queue changed meanwhile: look again
		dl.mu.Unlock()
		return true
	}
	dl.waiting = dl.waiting[1:]
	dl.savedAny = dl.savedAny || it.Book == nil // a chapter isn't the Library's to add
	held := dl.holdForNext()
	dl.mu.Unlock()
	if !held {
		dl.changed()
	}
	dl.finished(dl.listsHolding(it.Track.ID)...)
	return true
}

// blocked is why no song can start now, as a text key the Downloads page shows (the queue stalls),
// or, for a short wait that isn't worth showing, how long to wait.
func (dl *downloads) blocked() (why string, wait time.Duration) {
	switch dl.d.authState() {
	case authOK:
	case authUnknown:
		return "", retryIn // the sign-in check pokes the queue when it ends
	case authOffline:
		return "offline", 0
	case authRegion:
		return "region", 0
	case authExpired:
		return "expired", 0
	default:
		return "signin_first", 0
	}
	if why := dl.cardTrouble(); why != "" {
		return why, 0
	}
	dl.mu.Lock()
	back := dl.away
	dl.away = false
	dl.mu.Unlock()
	if back { // the user may have deleted or copied songs while the card was lent
		dl.d.saved.scan()
	}
	if dl.d.st.busy() { // the song playing comes first
		return "", waitStream
	}
	return "", 0
}

// cardTrouble is why the card can't take a song now, as a text key, or "".
func (dl *downloads) cardTrouble() string {
	if !cardReady() {
		dl.mu.Lock()
		dl.away = true
		dl.mu.Unlock()
		return "card_away"
	}
	free, err := freeBytes(filepath.Dir(dl.d.dir))
	if err != nil {
		log.Printf("queue: free space: %v", err)
		return ""
	}
	if free < minFree {
		return "card_full"
	}
	return ""
}

// sort is why a song's save failed: a reason to stall (a text key) for trouble the song isn't to
// blame for, which is tried again later, or else the song's own failure reason in the user's
// language.
func (dl *downloads) sort(err error) (stall, reason string) {
	var we yandex.WriteError
	var se *yandex.StatusError
	switch {
	case yandex.IsNoNetwork(err):
		return "offline", ""
	case errors.Is(err, yandex.ErrUnauthorized):
		dl.d.poke() // the sign-in loop checks the token again
		return "expired", ""
	case errors.Is(err, yandex.ErrRegion):
		return "region", ""
	case errors.As(err, &se) && (se.Status >= 500 || se.Status == 429 || se.Status == 408):
		return "yandex_busy", "" // Yandex down or busy for a while, not refusing this song
	case errors.As(err, &we):
		if why := dl.cardTrouble(); why != "" {
			return why, ""
		}
		log.Printf("queue: writing to the card: %v", err)
		return "card_error", ""
	}
	l := dl.d.language()
	switch {
	case errors.Is(err, errNoName):
		return "", l.t("fail_name")
	case errors.As(err, &se):
		return "", l.t("yandex_error")
	}
	return "", l.t("fail_other")
}

// fetch saves one song into the saved folder, or one chapter into its book's folder, and returns
// its path. A lossless song whose MP4 can't be converted is fetched again as MP3, as the stream does.
func (dl *downloads) fetch(ctx context.Context, it *item) (string, error) {
	t := it.Track
	progress := func(done, total int64) {
		dl.mu.Lock()
		if dl.cur == it {
			dl.done, dl.total = done, total
		}
		dl.mu.Unlock()
	}
	c := dl.d.client(dl.d.readToken())
	if it.Book != nil {
		return dl.fetchChapter(ctx, c, t, *it.Book, progress)
	}
	part := dl.d.saved.place(t)
	if part == "" {
		return "", errNoName
	}
	artist := t.AlbumArtist // as the saved folder chooses it
	if artist == "" && len(t.Artists) > 0 {
		artist = t.Artists[0]
	}
	info := tags.Info{Title: t.Title, Artist: t.ArtistLine(), Album: t.Album, AlbumArtist: artist, Year: t.Year,
		Track: t.Number, Disc: t.Disc}
	ext, err := fetchSong(ctx, c, t, apiQuality(readQuality(dl.d.dir, dl.d.account().HasPlus)), info, part, progress)
	if errors.Is(err, mp4flac.ErrLayout) || errors.Is(err, mp4flac.ErrNotFLAC) {
		log.Printf("queue: song %s: %v; fetching it as MP3", t.ID, err)
		ext, err = fetchSong(ctx, c, t, "hq", info, part, progress)
	}
	if err == nil {
		path := part + "." + ext
		if err = keepPart(path); err == nil {
			return path, nil
		}
	}
	// The album's and artist's folders go too if this song made them, so the Library shows no
	// empty ones; a folder with anything in it stays.
	os.Remove(filepath.Dir(part))
	os.Remove(filepath.Dir(filepath.Dir(part)))
	return "", err
}

// fetchChapter saves a book's chapter into the book's folder under "Audiobooks/" and returns its
// path. A chapter is always fetched as High quality MP3, whatever the Quality setting: a spoken book
// gains nothing from lossless, and the app counts as its own only chapter files named ".mp3", so
// one Yandex sends in another format is not kept and fails. It is tagged so the Library files it
// as an audiobook: its title without the book's in front, the book as its album, its place in the
// book as its number.
func (dl *downloads) fetchChapter(ctx context.Context, c *yandex.Client, t yandex.Track, b bookRef,
	progress func(done, total int64)) (string, error) {
	part := dl.d.saved.chapterPlace(b.Dir, t, b.Title)
	if part == "" {
		return "", errNoName
	}
	info := tags.Info{Title: chapterTitle(b.Title, t.Title), Artist: t.ArtistLine(), AlbumArtist: t.ArtistLine(),
		Album: b.Title, Track: t.Number, Genre: "Audiobook"}
	ext, err := fetchSong(ctx, c, t, "hq", info, part, progress)
	// ponytail: a chapter in a format other than MP3 is downloaded in full before it is thrown
	// away, as fetchSong tells the format only at the end; checking the codec get-file-info answers
	// before the download starts would save that download.
	if err == nil && ext != "mp3" {
		log.Printf("queue: chapter %s came as %s", t.ID, ext)
		os.Remove(part + "." + ext + ".part")
		err = errNotMP3
	}
	if err == nil {
		path := part + ".mp3"
		if err = keepPart(path); err == nil {
			return path, nil
		}
	}
	// The book's folder goes if it is left empty; the Audiobooks folder above it always stays.
	os.Remove(filepath.Dir(part))
	return "", err
}

// keepPart moves a whole download from path + ".part" to path once it is on the card (syncPart).
// On a failure the ".part" is removed and the card is blamed.
func keepPart(path string) error {
	err := syncPart(path + ".part")
	if err == nil {
		err = os.Rename(path+".part", path)
	}
	if err != nil {
		os.Remove(path + ".part")
		return yandex.WriteError{Err: err}
	}
	return nil
}

// syncPart makes sure a saved song's whole file is on the card before it is renamed into place: the
// card would otherwise keep the new name through a power cut while the song's data was still on
// its way, and the queue would count the broken file as saved. The stream's songs don't pay for it,
// so it is done here and not in fetchSong, after a FLAC's tags are written.
func syncPart(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0) // Windows can't sync a file opened only to read
	if err != nil {
		return err
	}
	err = syncFile(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// finished calls the hooks once songs have left the queue: onListDone for each of the lists given
// that has no song left waiting or under way, and onDrained when the queue is empty after saving a
// song. A finished list is forgotten unless a failed song of it may be tried again. A song that
// leaves the queue is passed the lists holding it (listsHolding): a song queued for one list may be
// in others saved after it.
func (dl *downloads) finished(lists ...string) {
	dl.mu.Lock()
	var done []string
	for _, key := range lists {
		// A list Clear Queue or Sign Out has forgotten is not done: it was given up.
		if _, kept := dl.lists[key]; kept && !dl.listQueued(key) {
			done = append(done, key)
		}
	}
	drained := dl.savedAny && dl.cur == nil && len(dl.waiting) == 0
	if drained {
		dl.savedAny = false
	}
	onListDone, onDrained := dl.onListDone, dl.onDrained
	dl.mu.Unlock()
	for _, key := range done {
		if onListDone != nil {
			onListDone(key)
		}
	}
	if drained && onDrained != nil {
		onDrained()
	}
	if len(done) == 0 {
		if drained {
			dl.changed() // savedAny, kept in the file, is cleared
		}
		return
	}
	dl.mu.Lock()
	for _, key := range done {
		if !dl.listQueued(key) && !dl.listFailed(key) {
			delete(dl.lists, key)
		}
	}
	dl.mu.Unlock()
	dl.changed()
}

// listsHolding is the keys of the lists being saved that hold the song id, in order.
func (dl *downloads) listsHolding(id string) []string {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	var keys []string
	for k, l := range dl.lists {
		if slices.Contains(l.IDs, id) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// listQueued is whether a song of the list is waiting or under way, whichever list it was queued
// for. Called with dl.mu held.
func (dl *downloads) listQueued(key string) bool {
	ids := idSet(dl.lists[key].IDs)
	if dl.cur != nil && !dl.dropped && ids[dl.cur.Track.ID] {
		return true
	}
	for _, it := range dl.waiting {
		if ids[it.Track.ID] {
			return true
		}
	}
	return false
}

// listFailed is whether a failed song is one of the list's. Called with dl.mu held.
func (dl *downloads) listFailed(key string) bool {
	ids := idSet(dl.lists[key].IDs)
	for _, it := range dl.failed {
		if ids[it.Track.ID] {
			return true
		}
	}
	return false
}

func idSet(ids []string) map[string]bool {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

// changed has queue.json written soon: at once after a quiet second, else a second after the last
// write, so a list of a thousand songs being queued or removed one by one is a write a second.
func (dl *downloads) changed() {
	dl.mu.Lock()
	defer dl.mu.Unlock()
	if dl.timer != nil || dl.closed || dl.held {
		return
	}
	// A timer that has fired can't be stopped, so its write checks that it is still the timer
	// wanted: a song's start may have written the queue and called it off meanwhile.
	var t *time.Timer
	t = time.AfterFunc(max(time.Until(dl.wrote.Add(writeEvery)), 0), func() { dl.save(false, &t) })
	dl.timer = t
}

// stopTimer calls off the write timed by changed. Called with dl.mu held.
func (dl *downloads) stopTimer() {
	if dl.timer != nil {
		dl.timer.Stop()
		dl.timer = nil
	}
}

// release lets changes held for a song's start be written in the usual way, when no song starts.
func (dl *downloads) release() {
	dl.mu.Lock()
	held := dl.held
	dl.held = false
	dl.mu.Unlock()
	if held {
		dl.changed()
	}
}

// writeNow writes queue.json at once.
func (dl *downloads) writeNow() { dl.save(false, nil) }

// save writes queue.json whole, or removes it when the queue is empty and nothing is owed to the
// Library (no list kept, no song saved and not yet asked for). Once run has ended only its
// own last write (final) goes through, so no write lands after the app has stopped. While the card
// is away nothing is written: the card's folder isn't there, and the next change writes it. A write
// a timer made (timer, read under dl.mu) is dropped when that timer was called off after it fired.
// ponytail: the whole queue is written at each song's start, about 0.5 MB for 1,000 songs waiting;
// lighter records for the waiting songs, or a log of changes appended to, would make it small.
func (dl *downloads) save(final bool, timer **time.Timer) {
	dl.wmu.Lock()
	defer dl.wmu.Unlock()
	dl.mu.Lock()
	if dl.closed && !final || timer != nil && dl.timer != *timer {
		dl.mu.Unlock()
		return
	}
	dl.stopTimer()
	dl.wrote = time.Now()
	q := queueFile{Lists: dl.lists, SavedAny: dl.savedAny}
	if dl.cur != nil && !dl.dropped {
		c := *dl.cur
		q.Current = &c
	}
	for _, it := range dl.waiting {
		q.Waiting = append(q.Waiting, *it)
	}
	for _, it := range dl.failed {
		q.Failed = append(q.Failed, *it)
	}
	b, err := json.Marshal(q)
	dl.mu.Unlock()
	if err != nil {
		log.Printf("queue: %v", err)
		return
	}
	if !cardReady() {
		return
	}
	if q.Current == nil && len(q.Waiting) == 0 && len(q.Failed) == 0 && len(q.Lists) == 0 && !q.SavedAny {
		if err := os.Remove(dl.file); err != nil && !os.IsNotExist(err) {
			log.Printf("queue: %v", err)
		}
		return
	}
	if err := writeQueue(dl.file, b); err != nil {
		log.Printf("queue: %v", err)
	}
}
