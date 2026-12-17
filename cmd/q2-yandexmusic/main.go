// q2-yandexmusic is a Q2 Pod card app for Yandex Music. It signs in with a code the user enters on
// their phone (Yandex's sign-in on another device, auth.go) and plays My Wave (wave.go): songs are
// fetched just ahead of the Q2 into a hidden folder it plays (stream.go), and each change of song
// is reported back so the wave adapts. Its text is English or Russian (text.go).
//
// Q2 Pod starts it from Streaming's Yandex Music row through the card folder's launcher
// (contrib/shanlingq2/launcher.sh) and draws its page from the replies it gives over Q2SPOT/1 on a
// Unix socket. The rules for card apps are in q2-pod's docs/internals.md, section "Card apps".
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// version is the release's tag; build.sh and the release workflow read it from this line.
const version = "q2-v0.10"

// idleFor is how long the page may go unused before the app stops by itself, so it never keeps
// running forgotten in the background.
var idleFor = 15 * time.Minute

type daemon struct {
	dir      string     // the app's folder on the card: the token and settings
	browse   string     // the Q2SPOT/1 socket the Q2's page connects to
	state    *q2.State  // the status file Q2 Pod reads
	st       *streamer  // songs fetched for the Q2 to play
	base     string     // Q2 Pod's files for the app, less their extensions: /tmp/q2-yandexmusic
	wave     *wave      // My Wave, once started (under mu)
	likes    likeState  // the user's liked and disliked songs (under mu)
	lists    *cache     // lists the pages show, kept a short while
	covers   *covers    // covers beside the pages' rows, for Q2 Pod
	saved    *saved     // the songs and chapters saved to the card, in "Yandex Music" and "Audiobooks" beside this folder
	dl       *downloads // the songs waiting to be saved to the card
	lib      *library   // saved playlists, and asking Q2 Pod to update its Library
	picks    *picks     // the saved songs and chapters ticked for deleting
	deviceID string     // this run's device id for signing in on another device
	ctx      context.Context

	mu        sync.Mutex
	used      time.Time // when the page last asked for something
	lang      lang
	auth      int            // the sign-in, as last found (authUnknown and the rest)
	acct      yandex.Account // the signed-in account, while authOK or authRegion
	code      signinCode     // what the QR page shows while signing in
	tried     time.Time      // when the sign-in loop last asked Yandex for the account or a code
	bookQuery string         // the last text searched for on the Books page, "" for none

	wake     chan struct{} // pokes the sign-in loop
	authDone chan struct{} // closed once the sign-in loop has ended
	quit     chan struct{}
	once     sync.Once
	fail     chan error // the browse socket's error, if it couldn't be served
}

func main() {
	dir := flag.String("dir", "/mnt/mmc/.yandexmusic", "the app's folder on the card")
	statusFile := flag.String("status-file", "/tmp/q2-yandexmusic.state", "the status file Q2 Pod reads")
	browse := flag.String("browse-socket", "/tmp/q2-yandexmusic.browse.sock", "Q2SPOT/1 for the Q2's page")
	flag.Parse()
	// The Q2 has 128 MB and no swap: collect garbage early and keep well under the rest.
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(40 << 20)
	q2.SetupLog("q2-yandexmusic")
	d := start(*dir, *statusFile, *browse)
	// Q2 Pod stops a card app with a TERM to its launcher loop, which passes it on to the app.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() { <-sig; d.shutdown() }()
	if err := d.run(); err != nil {
		// A non-zero exit makes the launcher's loop start the app again after its back-off.
		os.Exit(1)
	}
	// Exit 0 tells the launcher's loop that the app stopped on purpose, so it isn't restarted.
	os.Exit(0)
}

// start begins answering the page on the browse socket and signing in, and returns at once.
func start(dir, statusFile, browse string) *daemon {
	d := &daemon{dir: dir, browse: browse, state: &q2.State{Path: statusFile}, deviceID: randomID(10),
		used: time.Now(), lang: readLang(dir), wake: make(chan struct{}, 1), quit: make(chan struct{}),
		fail: make(chan error, 1), authDone: make(chan struct{})}
	d.ctx = ctxUntil(d.quit)
	d.base = strings.TrimSuffix(statusFile, ".state") // Q2 Pod's names: /tmp/q2-yandexmusic.play, .playing
	d.st = newStreamer(d, filepath.Join(dir, "stream"), d.base+".play", d.base+".playing")
	d.lists = newCache()
	d.covers = newCovers(d.base+".art", d.base+".covers") // /tmp/q2-yandexmusic.art, as Q2 Pod reads it
	d.covers.reset()
	d.saved = newSaved(filepath.Join(filepath.Dir(dir), "Yandex Music"), filepath.Join(filepath.Dir(dir), "Audiobooks"),
		filepath.Join(dir, "books.json"))
	d.saved.scan()
	d.lib = newLibrary(dir, d.base)
	d.picks = newPicks()
	d.dl = newDownloads(d, filepath.Join(dir, "queue.json"))
	d.sweepStream()
	d.writeState()
	go func() { d.authLoop(); close(d.authDone) }()
	go d.dl.run(d.ctx)
	go d.runLibrary(d.ctx)
	go func() {
		err := q2spot.Serve(browse, d.page)
		log.Printf("browse socket: %v", err)
		d.fail <- err
	}()
	log.Printf("%s starting", version)
	return d
}

// run waits until the app is asked to stop or its page has gone unused for idleFor (while no
// stream session runs and the download queue has nothing it can do), then removes
// the socket so the Q2 knows the app is gone. It returns the socket's error if the page can't be
// served, since an app the Q2 can't reach is no use running.
func (d *daemon) run() error {
	t := time.NewTicker(time.Second)
	if idleFor < time.Second {
		t.Reset(idleFor / 3) // tests use a short idle time
	}
	defer t.Stop()
	for {
		select {
		case <-d.quit:
			d.finish()
			log.Printf("stopped")
			return nil
		case err := <-d.fail:
			d.shutdown()
			d.finish()
			return err
		case <-t.C:
			d.writeState()
			d.mu.Lock()
			idle := time.Since(d.used)
			d.mu.Unlock()
			if idle > idleFor && !d.st.active() && !d.dl.working() {
				log.Printf("idle: stopping")
				d.shutdown()
			}
		}
	}
}

// finish removes the socket and the status file once the sign-in loop, the download queue and the
// library's work have ended, so none of them writes to the card or the status file afterwards.
func (d *daemon) finish() {
	d.st.stop()
	<-d.authDone
	<-d.dl.ended
	<-d.lib.ended
	os.Remove(d.browse)
	d.state.Remove()
}

// shutdown asks run to end. A TERM and the page's Stop row can both call it, so it is safe to call
// more than once.
func (d *daemon) shutdown() { d.once.Do(func() { close(d.quit) }) }

// language is the language the app's text is in.
func (d *daemon) language() lang {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lang
}

// page answers one request from the Q2's page.
func (d *daemon) page(req q2spot.Request) q2spot.Reply {
	d.mu.Lock()
	d.used = time.Now()
	l := d.lang
	d.mu.Unlock()
	by := time.Now().Add(replyBudget) // when this request's reply has to be on its way
	switch req.Op {
	case "caps":
		var rows []q2spot.Row
		for _, op := range []string{"caps", "menu", "settings", "wavesettings", "waveset", "tracks", "playlists", "albums", "artists", "artist", "artistalbums", "play", "search", "found", "goto",
			"wave", "song", "like", "unlike", "dislike", "save", "savesong", "unqueue", "retry", "retryall", "clearqueue", "downloads", "saved", "pick", "tick", "tickall", "unpick", "todelete", "deletepicked", "books", "book", "bookfound", "savebook", "savedbooks", "pickbooks", "tickbook", "quality", "language", "signout", "stop"} {
			rows = append(rows, q2spot.Row{Kind: "op", URI: op})
		}
		return q2spot.Reply{Message: version, Rows: rows}
	case "menu":
		return d.menu(l)
	case "wave":
		if d.authState() != authOK {
			return q2spot.Fail(q2spot.Login, l.t("signin_first"))
		}
		d.startWave()
		return q2spot.Reply{Message: l.t("wave_starting")}
	case "settings":
		return d.settingsPage(l)
	case "wavesettings":
		return d.waveSettingsPage(l)
	case "waveset":
		return d.waveSet(l, req.Arg(0))
	case "tracks":
		return d.tracksPage(l, req.Arg(0), cursorArg(req, 1), by)
	case "playlists":
		return d.playlistsPage(l, cursorArg(req, 0), by)
	case "albums":
		return d.albumsPage(l, cursorArg(req, 0), by)
	case "artists":
		return d.artistsPage(l, cursorArg(req, 0), by)
	case "artist":
		return d.artistPage(l, req.Arg(0), cursorArg(req, 1), by)
	case "artistalbums":
		return d.artistAlbumsPage(l, req.Arg(0), cursorArg(req, 1), by)
	case "goto":
		return d.gotoPage(l, req.Arg(0), req.Arg(1), cursorArg(req, 2), by)
	case "play":
		return d.play(l, req.Arg(0))
	case "search":
		return d.searchPage(l, req.Arg(0), by)
	case "found":
		return d.foundPage(l, req.Arg(0), cursorArg(req, 1), by)
	case "song":
		return d.songPage(l, by)
	case "like", "unlike":
		return d.setLike(l, req.Arg(0), req.Op == "like", by)
	case "dislike":
		return d.dislike(l, req.Arg(0), by)
	case "save":
		return d.save(l, req.Arg(0), by)
	case "downloads":
		return d.downloadsPage(l)
	case "saved":
		artist, cursor := d.savedArgs(req)
		return d.savedPage(l, artist, cursor)
	case "savesong":
		return d.saveSong(l, req.Arg(0))
	case "pick":
		where, cursor := d.pickArgs(req)
		return d.pickPage(l, where, cursor)
	case "tick":
		return d.tick(req.Arg(0))
	case "tickall":
		return d.tickAll(req.Arg(0))
	case "unpick":
		d.picks.clear()
		return q2spot.Reply{}
	case "todelete":
		return d.toDeletePage(l)
	case "deletepicked":
		return d.deletePicked(l)
	case "unqueue":
		if !d.dl.remove(req.Arg(0)) {
			return q2spot.Fail(q2spot.Unavailable, l.t("not_queued"))
		}
		return q2spot.Reply{Message: l.t("unqueued")}
	case "retry":
		if req.Arg(0) == "" || d.dl.retry(req.Arg(0)) == 0 {
			return q2spot.Fail(q2spot.Unavailable, l.t("not_queued"))
		}
		return q2spot.Reply{Message: savingText(l, 1)}
	case "retryall":
		n := d.dl.retry("")
		if n == 0 {
			return q2spot.Fail(q2spot.Unavailable, l.t("nothing_failed"))
		}
		return q2spot.Reply{Message: savingText(l, n)}
	case "clearqueue":
		d.dl.clear()
		return q2spot.Reply{Message: l.t("queue_cleared")}
	case "books":
		if req.Arg(0) == "find" { // the Search Books row's text: "books find <text>"
			d.mu.Lock()
			d.bookQuery = strings.TrimSpace(req.Arg(1))
			d.mu.Unlock()
			return d.booksPage(l, "", by)
		}
		return d.booksPage(l, cursorArg(req, 0), by)
	case "bookfound":
		return d.bookFoundPage(l, req.Arg(0), cursorArg(req, 1), by)
	case "book":
		return d.bookPage(l, req.Arg(0), cursorArg(req, 1), by)
	case "savebook":
		return d.saveBook(l, req.Arg(0), by)
	case "savedbooks":
		return d.savedBooksPage(l, cursorArg(req, 0))
	case "pickbooks":
		return d.pickBooksPage(l, cursorArg(req, 0))
	case "tickbook":
		return d.tickBook(req.Arg(0))
	case "quality":
		q := nextQuality(readQuality(d.dir, d.account().HasPlus))
		if err := writeQuality(d.dir, q); err != nil {
			log.Printf("saving the quality: %v", err)
			return q2spot.Fail(q2spot.Error, l.t("quality_error"))
		}
		return q2spot.Reply{Message: l.t("quality_" + q)}
	case "language":
		next := langRU
		if l == langRU {
			next = langEN
		}
		if err := writeLang(d.dir, next); err != nil {
			log.Printf("saving the language: %v", err)
			return q2spot.Fail(q2spot.Error, l.t("lang_error"))
		}
		d.mu.Lock()
		d.lang = next
		d.mu.Unlock()
		d.writeState() // the QR page's note follows the language
		return q2spot.Reply{Message: next.t("language")}
	case "signout":
		if err := d.signOut(); err != nil {
			log.Printf("signing out: %v", err)
			return q2spot.Fail(q2spot.Error, l.t("signout_error"))
		}
		return q2spot.Reply{Message: l.t("signed_out")}
	case "stop":
		// Pause and clear what the app played, then stop; the reply goes first, as clearing takes
		// up to a second while Q2 Pod takes the pause.
		// ponytail: a reply that takes longer than 300 ms to send is cut off; stopping once the reply
		// is written, which needs a hook in q2spot.Serve, would remove the fixed wait.
		go func() { time.Sleep(300 * time.Millisecond); d.clearStream(); d.shutdown() }()
		return q2spot.Reply{Message: l.t("stopped")}
	}
	return q2spot.Fail(q2spot.Unsupported, l.t("unsupported"))
}

// menu is the app's first page: the sign-in as last found, then Language and Stop. Offline, signed
// out, with the sign-in expired, or where Yandex Music isn't available, a Saved Books row comes
// before Language while books are on the card. Its message "refresh" has the Q2 ask again every 2
// seconds, so entering the code on the phone shows here.
func (d *daemon) menu(l lang) q2spot.Reply {
	d.recheckOffline()
	state := d.authState()
	var rows []q2spot.Row
	switch state {
	case authUnknown:
		rows = append(rows, q2spot.Row{Kind: "info", Title: l.t("signing_in")})
	case authSignedOut:
		rows = append(rows, q2spot.Row{Kind: "remote", Title: l.t("signin_phone"), Subtitle: l.t("signin_sub")})
	case authExpired:
		rows = append(rows, q2spot.Row{Kind: "info", Title: l.t("expired")},
			q2spot.Row{Kind: "remote", Title: l.t("signin_again"), Subtitle: l.t("signin_sub")})
	case authOffline:
		rows = append(rows, q2spot.Row{Kind: "info", Title: l.t("offline"), Subtitle: l.t("offline_sub")})
	case authRegion:
		rows = append(rows, q2spot.Row{Kind: "info", Title: l.t("region"), Subtitle: l.t("region_sub")},
			q2spot.Row{Kind: "action", URI: "signout", Title: l.t("signout")})
	case authOK:
		// Browsing first; the account, Quality, Language and Sign Out are on the Settings page.
		// My Wave's row says when it plays and names its settings: the playing wave's own, else the
		// ones the next wave starts with.
		var sub []string
		settings := readWaveSettings(d.dir)
		if d.waveActive() {
			sub = append(sub, l.t("playing"))
			d.mu.Lock()
			if d.wave != nil { // Sign Out may have ended it since
				settings = d.wave.settings
			}
			d.mu.Unlock()
		}
		if names := settings.summary(l); names != "" {
			sub = append(sub, names)
		}
		wave := q2spot.Row{Kind: "action", URI: "wave", Title: l.t("wave"), Subtitle: strings.Join(sub, " · ")}
		rows = append(rows, q2spot.Row{Kind: "search", Title: l.t("search_hint")}, wave,
			q2spot.Row{Kind: "list", URI: "wavesettings", Title: l.t("wave_settings")})
		if _, saved := d.savedPlaying(); d.st.active() || saved {
			rows = append(rows, q2spot.Row{Kind: "list", URI: "song", Title: l.t("now_playing")})
		}
		rows = append(rows,
			q2spot.Row{Kind: "list", URI: "tracks", Title: l.t("liked_songs"), Context: "liked"},
			q2spot.Row{Kind: "list", URI: "playlists", Title: l.t("playlists")},
			q2spot.Row{Kind: "list", URI: "albums", Title: l.t("albums")},
			q2spot.Row{Kind: "list", URI: "artists", Title: l.t("artists")},
			q2spot.Row{Kind: "list", URI: "tracks", Title: l.t("chart"), Context: "chart"},
			q2spot.Row{Kind: "list", URI: "books", Title: l.t("books")},
			q2spot.Row{Kind: "list", URI: "downloads", Title: l.t("downloads"), Subtitle: d.queueCount(l)},
			q2spot.Row{Kind: "list", URI: "saved", Title: l.t("saved_songs")},
			q2spot.Row{Kind: "list", URI: "settings", Title: l.t("settings")},
			q2spot.Row{Kind: "action", URI: "stop", Title: l.t("stop")})
		return q2spot.Reply{Message: "refresh", Rows: rows}
	}
	switch state {
	case authOffline, authSignedOut, authExpired, authRegion: // the books on the card play without Yandex
		if d.saved.hasBooks() {
			rows = append(rows, q2spot.Row{Kind: "list", URI: "savedbooks", Title: l.t("saved_books")})
		}
	}
	rows = append(rows, q2spot.Row{Kind: "action", URI: "language", Title: l.t("language")},
		q2spot.Row{Kind: "action", URI: "stop", Title: l.t("stop")})
	return q2spot.Reply{Message: "refresh", Rows: rows}
}
