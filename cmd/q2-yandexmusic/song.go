package main

import (
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// The This Song page, which Now Playing's ⋯ opens while the app's songs play (q2app's
// more=song This Song, Q2 Pod 1.8.1 and later) and the menu's Now Playing row opens too: the
// playing song, whether it is liked on Yandex, and Like, Unlike and Dislike.

// likeState is the user's liked and disliked songs by id, read once per sign-in and kept in step
// with each change made here.
type likeState struct {
	loaded          bool
	liked, disliked map[string]bool
}

// playingFile is where Q2 Pod writes the path of the card song the player has, while its capability
// file lists "playing". The file is absent when nothing, or a song not on the card, is loaded.
var playingFile = "/tmp/q2-playing"

// playingTrack is the song the Q2 plays from the current session, and its place there.
func (d *daemon) playingTrack() (yandex.Track, int, bool) {
	pos := d.st.position()
	if pos < 0 {
		return yandex.Track{}, -1, false
	}
	t, ok := d.st.trackAt(pos)
	return t, pos, ok
}

// savedPlaying is the id of the song saved to the card that the Q2 has, when Q2 Pod reports one:
// its capability file lists "playing" and playingFile names a song file under the saved folder.
// The file can be missing for up to half a second between two songs; that reads as none.
func (d *daemon) savedPlaying() (id string, ok bool) {
	if !hasCap("playing") {
		return "", false
	}
	b, err := os.ReadFile(playingFile)
	if err != nil {
		return "", false
	}
	return songIDIn(d.saved.root, strings.TrimSpace(string(b)))
}

// savedTrack is the Yandex track of the saved song the Q2 has, looked up on Yandex through the
// list cache (the page, a Like and a Dislike ask for it in turn). id must be the song Q2 Pod
// reports, so the actions can't be aimed at any other song.
func (d *daemon) savedTrack(id string, by time.Time) (yandex.Track, error) {
	if playing, ok := d.savedPlaying(); !ok || playing != id {
		return yandex.Track{}, errNotPlaying
	}
	li, err := d.lists.getBy("song	"+id, by, func() (listing, error) {
		ts, err := d.client(d.readToken()).TracksByID(d.ctx, []string{id})
		return listing{tracks: ts}, err
	})
	if err != nil {
		return yandex.Track{}, err
	}
	if len(li.tracks) == 0 {
		return yandex.Track{}, errNotPlaying // removed from Yandex's catalogue
	}
	return li.tracks[0], nil
}

// errNotPlaying is a song that is neither in the stream session nor the saved song the Q2 has.
var errNotPlaying = errors.New("song is not playing")

// songFailure is the answer for a song that can't be found: gone, or its lookup failing.
func songFailure(l lang, err error) q2spot.Reply {
	if errors.Is(err, errNotPlaying) {
		return q2spot.Fail(q2spot.Unavailable, l.t("song_gone"))
	}
	return listFail(l, err)
}

// loadLikes reads the liked and disliked songs the first time the page needs them.
func (d *daemon) loadLikes() {
	d.mu.Lock()
	loaded, uid := d.likes.loaded, d.acct.UID
	d.mu.Unlock()
	if loaded || uid == 0 {
		return
	}
	c := d.client(d.readToken())
	liked, err := c.LikedTracks(d.ctx, uid)
	if err != nil {
		log.Printf("reading liked songs: %v", err)
		return
	}
	disliked, err := c.DislikedTracks(d.ctx, uid)
	if err != nil {
		log.Printf("reading disliked songs: %v", err)
		return
	}
	st := likeState{loaded: true, liked: map[string]bool{}, disliked: map[string]bool{}}
	for _, id := range liked {
		st.liked[id] = true
	}
	for _, id := range disliked {
		st.disliked[id] = true
	}
	d.mu.Lock()
	d.likes = st
	d.mu.Unlock()
}

func (d *daemon) isLiked(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.likes.liked[id]
}

// songPage is the This Song page; its message "refresh" keeps it on the song playing.
// A session's song wins; otherwise it is the saved song the Q2 has, if any.
func (d *daemon) songPage(l lang, by time.Time) q2spot.Reply {
	t, _, ok := d.playingTrack()
	session := ok
	if !ok {
		if id, on := d.savedPlaying(); on {
			var err error
			if t, err = d.savedTrack(id, by); err != nil {
				return songFailure(l, err)
			}
			ok = true
		}
	}
	if !ok {
		// Still "refresh": right after a Dislike the next song isn't playing yet, and the page
		// should show it as soon as it is, not stay on this row.
		return q2spot.Reply{Message: "refresh", Rows: []q2spot.Row{{Kind: "info", Title: l.t("nothing_playing")}}}
	}
	d.loadLikes()
	like := q2spot.Row{Kind: "action", URI: "like", Title: l.t("like"), Context: t.ID}
	if d.isLiked(t.ID) {
		like = q2spot.Row{Kind: "action", URI: "unlike", Title: l.t("liked"), Subtitle: l.t("press_remove"), Context: t.ID}
	}
	dislike := q2spot.Row{Kind: "action", URI: "dislike", Title: l.t("dislike"), Context: t.ID}
	if session { // a saved song the Q2 has isn't skipped by a Dislike
		dislike.Subtitle = l.t("dislike_sub")
	}
	// Last, saving it to the card; once it is there the row says so. A saved song the Q2 has is on
	// the card already.
	save := q2spot.Row{Kind: "info", Title: l.t("on_card")}
	if p, on := d.saved.path(t.ID); session && !(on && exists(p)) {
		save = q2spot.Row{Kind: "action", URI: "savesong", Title: l.t("save_song"), Context: t.ID}
	}
	return q2spot.Reply{Message: "refresh", Rows: []q2spot.Row{
		{Kind: "info", Title: t.Title, Subtitle: t.ArtistLine()},
		like,
		dislike,
		save,
	}}
}

// saveSong queues the session's song with this id to be saved to the card: This Song's Save to the
// Card row. Only a song of the playing session can be asked for here, as the page shows no other.
func (d *daemon) saveSong(l lang, id string) q2spot.Reply {
	switch d.authState() {
	case authOK, authOffline:
	case authRegion:
		return q2spot.Fail(q2spot.Error, l.t("region"))
	default:
		return q2spot.Fail(q2spot.Login, l.t("signin_first"))
	}
	t, _, ok := d.st.trackByID(id)
	if !ok {
		return q2spot.Fail(q2spot.Error, l.t("song_gone"))
	}
	if !t.Available {
		return q2spot.Fail(q2spot.Unavailable, l.t("not_available"))
	}
	n, queued := d.dl.add([]yandex.Track{t}, "", "", nil)
	switch {
	case n > 0:
		return q2spot.Reply{Message: savingText(l, n)}
	case queued > 0:
		return q2spot.Reply{Message: l.t("already_queued")}
	}
	return q2spot.Reply{Message: l.t("already_saved")}
}

// setLike likes the song id (the session's, or the saved song the Q2 has), or removes the like, on
// Yandex and tells My Wave.
func (d *daemon) setLike(l lang, id string, liked bool, by time.Time) q2spot.Reply {
	if d.authState() != authOK {
		return q2spot.Fail(q2spot.Login, l.t("signin_first"))
	}
	t, _, ok := d.st.trackByID(id)
	if !ok {
		var err error
		if t, err = d.savedTrack(id, by); err != nil {
			return songFailure(l, err)
		}
	}
	if err := d.client(d.readToken()).SetLike(d.ctx, d.account().UID, t, liked); err != nil {
		log.Printf("like %s: %v", t.ID, err)
		return yandexFail(l, err)
	}
	d.mu.Lock()
	if d.likes.liked == nil {
		d.likes.liked = map[string]bool{}
	}
	if liked {
		d.likes.liked[id] = true
	} else {
		delete(d.likes.liked, id)
	}
	w := d.wave
	d.mu.Unlock()
	ev, msg := "like", l.t("liked_msg")
	if !liked {
		ev, msg = "unlike", l.t("unliked_msg")
	}
	if w != nil {
		w.report(yandex.WaveEvent{Type: ev, TrackID: t.Key(), At: now()})
	}
	return q2spot.Reply{Message: msg}
}

// yandexFail is the page's answer to a refused request: offline, signed out or another error.
func yandexFail(l lang, err error) q2spot.Reply {
	switch {
	case yandex.IsNoNetwork(err):
		return q2spot.Fail(q2spot.Offline, l.t("offline"))
	case errors.Is(err, yandex.ErrUnauthorized):
		return q2spot.Fail(q2spot.Login, l.t("expired"))
	}
	return q2spot.Fail(q2spot.Error, l.t("yandex_error"))
}

// dislike dislikes the session's song id on Yandex, tells My Wave with how long it played, and
// skips it at once when it is the one playing. A saved song the Q2 has is only told to Yandex: it
// is not part of a session, so there is nothing to skip and no My Wave play time to report.
// ponytail: "playing" is the last song Q2 Pod named in .playing, which stops changing once another
// queue plays; the user's own music started within streamIdle of My Wave could be replaced by the
// skip's new folder. Q2 Pod opens the page from ⋯ only while the app's queue plays, so only the
// menu's Now Playing row reaches this then. A position file for folder queues would remove it.
func (d *daemon) dislike(l lang, id string, by time.Time) q2spot.Reply {
	if d.authState() != authOK {
		return q2spot.Fail(q2spot.Login, l.t("signin_first"))
	}
	t, place, inSession := d.st.trackByID(id)
	if !inSession {
		var err error
		if t, err = d.savedTrack(id, by); err != nil {
			return songFailure(l, err)
		}
	}
	if err := d.client(d.readToken()).Dislike(d.ctx, d.account().UID, t); err != nil {
		log.Printf("dislike %s: %v", t.ID, err)
		return yandexFail(l, err)
	}
	d.mu.Lock()
	if d.likes.disliked == nil {
		d.likes.disliked = map[string]bool{}
	}
	d.likes.disliked[id] = true
	delete(d.likes.liked, id)
	w := d.wave
	d.mu.Unlock()
	if !inSession {
		return q2spot.Reply{Message: l.t("disliked_only")}
	}
	if w != nil {
		w.report(yandex.WaveEvent{Type: "dislike", TrackID: t.Key(), Played: w.played(), At: now()})
	}
	if d.st.position() == place {
		d.st.skipFrom(place)
	}
	return q2spot.Reply{Message: l.t("disliked_msg")}
}
