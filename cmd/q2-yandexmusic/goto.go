package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// Go to Album and Go to Artist on a song the app played (q2-pod's docs/internals.md, "Go to on a
// card app's song"). With goto=1 in the app's q2app, Q2 Pod opens the app's page for a song under
// the app's folder at the level "goto album <path>" or "goto artist <path>", and the app answers
// with that album's songs or that artist's page. Where Q2 Pod has tabs ("sections"), the artist's
// page is two tabs, Top Songs and Albums, swiped between by touch.

// idInName is the Yandex id at the end of a song's file name: "001 - Title [id].mp3". An id is
// only ASCII letters, digits, "-" and "_", so a name with anything else is not one of the app's.
var idInName = regexp.MustCompile(`\[([A-Za-z0-9_-]+)\]\.[A-Za-z0-9]+$`)

// songID is the Yandex id of the song at path, when path is one of the app's songs: a file under
// dir whose name ends with the id in brackets, as the app names the songs it fetches.
func songID(dir, path string) (string, bool) { return songIDIn(dir, path) }

// songIDIn is the Yandex id of the song at path, when path is a file under root whose name ends
// with the id in brackets.
func songIDIn(root, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	clean := filepath.Clean(path)
	if !strings.HasPrefix(clean, filepath.Clean(root)+string(filepath.Separator)) {
		return "", false
	}
	m := idInName.FindStringSubmatch(filepath.Base(clean))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// gotoPage answers Go to Album (what "album") or Go to Artist ("artist") for the song at path.
func (d *daemon) gotoPage(l lang, what, path, cursor string, by time.Time) q2spot.Reply {
	// Go to often starts the app, so its request can come while the saved sign-in is still being
	// checked: only a missing or refused sign-in stops it. Yandex being unreachable is said by
	// the lookup's own failure, as on the list pages.
	if s := d.authState(); s == authSignedOut || s == authExpired {
		return q2spot.Fail(q2spot.Login, l.t("signin_first"))
	}
	id, ok := songID(d.dir, path)
	if !ok {
		return q2spot.Fail(q2spot.Error, l.t("goto_unknown"))
	}
	t, _, ok := d.st.trackByID(id)
	if !ok {
		// A song from an earlier session, or from before the app started again. The lookup goes
		// through the list cache: it is asked once for the level and its More… pages, and a slow
		// Yandex gets Loading… after answerIn rather than outlasting Q2 Pod's wait.
		li, err := d.lists.getBy("goto\t"+id, by, func() (listing, error) {
			ts, err := d.client(d.readToken()).TracksByID(d.ctx, []string{id})
			return listing{tracks: ts}, err
		})
		if err != nil {
			return listFail(l, err)
		}
		if len(li.tracks) == 0 {
			return q2spot.Fail(q2spot.Error, l.t("goto_unknown"))
		}
		t = li.tracks[0]
	}
	if what == "album" {
		if t.AlbumID == "" {
			return q2spot.Fail(q2spot.Error, l.t("goto_no_album"))
		}
		return d.tracksPage(l, "album:"+t.AlbumID, cursor, by)
	}
	artist := firstArtist(t)
	if artist == "" {
		return q2spot.Fail(q2spot.Error, l.t("goto_no_artist"))
	}
	if cursor == "" && hasCap("sections") {
		return q2spot.Reply{Message: "sections", Rows: []q2spot.Row{
			{Kind: "list", URI: "tracks", Title: l.t("top_songs"), Context: "artist:" + artist},
			{Kind: "list", URI: "artistalbums", Title: l.t("albums"), Context: artist},
		}}
	}
	return d.artistPage(l, artist, cursor, by)
}

// firstArtist is the id of the song's first artist, the one Go to Artist opens; "" when it has none.
func firstArtist(t yandex.Track) string {
	if len(t.ArtistIDs) == 0 {
		return ""
	}
	return t.ArtistIDs[0]
}
