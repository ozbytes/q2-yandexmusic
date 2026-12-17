package yandex

import (
	"context"
	"errors"
	"time"
)

// ErrUnknownSession is Yandex no longer knowing a My Wave session: start a new one.
var ErrUnknownSession = errors.New("yandex: the My Wave session has ended")

// Wave is a My Wave session and its latest batch of songs.
type Wave struct {
	SessionID, BatchID string
	Tracks             []Track
}

type waveJSON struct {
	RadioSessionID string `json:"radioSessionId"`
	BatchID        string `json:"batchId"`
	UnknownSession bool   `json:"unknownSession"`
	Sequence       []struct {
		Track *trackJSON `json:"track"`
	} `json:"sequence"`
}

func (w waveJSON) wave(sessionID string) Wave {
	if w.RadioSessionID != "" {
		sessionID = w.RadioSessionID
	}
	out := Wave{SessionID: sessionID, BatchID: w.BatchID}
	for _, s := range w.Sequence {
		if s.Track != nil && s.Track.ID != "" {
			out.Tracks = append(out.Tracks, s.Track.track())
		}
	}
	return out
}

// WaveStart starts a My Wave session from seeds ("user:onyourwave" is the user's own wave).
func (c *Client) WaveStart(ctx context.Context, seeds []string) (Wave, error) {
	body := struct {
		Seeds                   []string `json:"seeds"`
		IncludeTracksInResponse bool     `json:"includeTracksInResponse"`
	}{seeds, true}
	var r waveJSON
	if err := c.postJSON(ctx, "/rotor/session/new", body, &r); err != nil {
		return Wave{}, err
	}
	return r.wave(""), nil
}

// WaveMore is the session's next batch. queue is every song handed out so far (Track.Key), so
// none comes again.
func (c *Client) WaveMore(ctx context.Context, sessionID string, queue []string) (Wave, error) {
	if queue == nil {
		queue = []string{}
	}
	body := struct {
		Queue []string `json:"queue"`
	}{queue}
	var r waveJSON
	if err := c.postJSON(ctx, "/rotor/session/"+sessionID+"/tracks", body, &r); err != nil {
		return Wave{}, err
	}
	if r.UnknownSession {
		return Wave{}, ErrUnknownSession
	}
	return r.wave(sessionID), nil
}

// WaveEvent is a report to My Wave: radioStarted, trackStarted, trackFinished, skip, like, unlike
// or dislike. TrackID is Track.Key; Played is how long the song played, for trackFinished, skip
// and dislike.
type WaveEvent struct {
	Type, TrackID string
	Played        time.Duration
	At            time.Time
}

// WaveFeedback reports ev in the session, for the batch the song came in.
func (c *Client) WaveFeedback(ctx context.Context, sessionID, batchID string, ev WaveEvent) error {
	type event struct {
		Type      string   `json:"type"`
		Timestamp string   `json:"timestamp"`
		TrackID   string   `json:"trackId,omitempty"`
		Played    *float64 `json:"totalPlayedSeconds,omitempty"`
	}
	e := event{Type: ev.Type, Timestamp: ev.At.UTC().Format("2006-01-02T15:04:05.000Z")}
	if ev.Type != "radioStarted" {
		e.TrackID = ev.TrackID
	}
	if ev.Type == "trackFinished" || ev.Type == "skip" || ev.Type == "dislike" { // as the SDK requires
		s := ev.Played.Seconds()
		e.Played = &s
	}
	body := struct {
		Event   event  `json:"event"`
		BatchID string `json:"batchId,omitempty"`
	}{e, batchID}
	var ok any
	return c.postJSON(ctx, "/rotor/session/"+sessionID+"/feedback", body, &ok)
}
