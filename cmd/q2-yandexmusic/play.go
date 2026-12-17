package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// listSource hands a session a list's songs from the one chosen, passing over those Yandex won't
// play, and ends after the last.
type listSource struct {
	tracks []yandex.Track
	i      int
}

func (s *listSource) next(ctx context.Context) (yandex.Track, error) {
	for s.i < len(s.tracks) {
		t := s.tracks[s.i]
		s.i++
		if t.Available {
			return t, nil
		}
	}
	return yandex.Track{}, errEndOfList
}

// startList plays tracks from place from in a new session, replacing whatever the app was playing;
// My Wave, if it was, stops reporting.
func (d *daemon) startList(tracks []yandex.Track, from int) {
	d.mu.Lock()
	d.wave = nil
	d.mu.Unlock()
	d.st.start(&listSource{tracks: tracks, i: from}, nil)
}

// play is the op behind Play All (context "##<key>") and a song's row ("<index>#<id>#<key>"). The
// list comes from the cache, fetched again if it has expired; the song is found by its id when the
// list changed since the page showed it, or the list plays from its start.
func (d *daemon) play(l lang, arg string) q2spot.Reply {
	if d.authState() != authOK {
		return q2spot.Fail(q2spot.Login, l.t("signin_first"))
	}
	parts := strings.SplitN(arg, "#", 3)
	if len(parts) != 3 {
		return q2spot.Fail(q2spot.Bad, l.t("unsupported"))
	}
	index, id, key := parts[0], parts[1], parts[2]
	li, err := d.tracksListing(key, time.Time{})
	if errors.Is(err, errLoading) {
		// An action's message is shown as its toast: not "refresh", which only a list's reply means.
		return q2spot.Fail(q2spot.Unavailable, l.t("still_loading"))
	}
	if err != nil {
		return listFail(l, err)
	}
	from := 0
	if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(li.tracks) && li.tracks[i].ID == id {
		from = i
	} else if id != "" {
		for i, t := range li.tracks {
			if t.ID == id {
				from = i
				break
			}
		}
	}
	if len(li.tracks) == 0 {
		return q2spot.Fail(q2spot.Unavailable, l.t("nothing_here"))
	}
	d.startList(li.tracks, from)
	return q2spot.Reply{Message: l.t("playing")}
}
