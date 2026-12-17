package main

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// finishedWithin is how close to its end a song must have played to count as finished rather than
// skipped.
const finishedWithin = 15 * time.Second

// wave is My Wave as a session's song source: it hands out the session's songs batch by batch and
// reports what the Q2 does with them, so the wave adapts as it does on the phone.
type wave struct {
	d        *daemon
	settings waveSettings // the settings the wave started with, which the menu names while it plays
	seeds    []string     // their seeds, kept if Yandex forgets the session and it starts again

	mu      sync.Mutex
	sid     string            // Yandex's session
	batch   string            // the latest batch, for songs not in batchOf
	buf     []yandex.Track    // songs received, not yet handed out
	handed  []string          // every song handed out (Track.Key), so none comes again
	batchOf map[string]string // the batch each song came in, for its reports
	since   time.Time         // when the playing song started

	reports chan waveReport // waiting to be sent, in order
}

func newWave(d *daemon) *wave {
	s := readWaveSettings(d.dir)
	w := &wave{d: d, settings: s, seeds: s.seeds(), batchOf: map[string]string{},
		reports: make(chan waveReport, 64)}
	go w.send()
	return w
}

// next is the wave's next song: from the batch at hand, else the session's next batch. A session
// Yandex has forgotten is started again.
func (w *wave) next(ctx context.Context) (yandex.Track, error) {
	w.mu.Lock()
	sid, empty, handed := w.sid, len(w.buf) == 0, append([]string(nil), w.handed...)
	w.mu.Unlock()
	if sid == "" || empty {
		c := w.d.client(w.d.readToken())
		var wv yandex.Wave
		var err error
		if sid != "" {
			wv, err = c.WaveMore(ctx, sid, handed)
		}
		started := false
		if sid == "" || errors.Is(err, yandex.ErrUnknownSession) {
			wv, err = c.WaveStart(ctx, w.seeds)
			started = true
		}
		if err != nil {
			return yandex.Track{}, err
		}
		if len(wv.Tracks) == 0 {
			return yandex.Track{}, errors.New("My Wave sent no songs")
		}
		w.mu.Lock()
		w.sid, w.batch, w.buf = wv.SessionID, wv.BatchID, append(w.buf, wv.Tracks...)
		w.mu.Unlock()
		if started {
			w.report(yandex.WaveEvent{Type: "radioStarted", At: now()})
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.buf[0]
	w.buf = w.buf[1:]
	w.handed = append(w.handed, t.Key())
	w.batchOf[t.Key()] = w.batch
	return t, nil
}

// moved is told each change of the playing song by place. Going forward, the song left counts as
// finished when it played to within finishedWithin of its end, else as skipped; going back
// (Previous) reports only the song that starts.
// ponytail: played time counts pauses, as Q2 Pod reports a position only for URL queues.
func (w *wave) moved(from, to int, at time.Time) {
	w.mu.Lock()
	played := at.Sub(w.since)
	w.since = at
	w.mu.Unlock()
	if from >= 0 && to > from {
		if t, ok := w.d.st.trackAt(from); ok {
			if next, ok := w.d.st.nextPlace(from); ok && to == next && t.Duration > 0 &&
				played >= t.Duration-finishedWithin {
				w.report(yandex.WaveEvent{Type: "trackFinished", TrackID: t.Key(), Played: t.Duration, At: at})
			} else {
				w.report(yandex.WaveEvent{Type: "skip", TrackID: t.Key(), Played: played, At: at})
			}
		}
	}
	if t, ok := w.d.st.trackAt(to); ok {
		w.report(yandex.WaveEvent{Type: "trackStarted", TrackID: t.Key(), At: at})
	}
}

// played is how long the playing song has played, as moved last timed it.
func (w *wave) played() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.since.IsZero() {
		return 0
	}
	return now().Sub(w.since)
}

// report queues ev for Yandex. One sender per wave sends them in order; a failure, or a queue
// full while Yandex is unreachable, only loses that report.
func (w *wave) report(ev yandex.WaveEvent) {
	w.mu.Lock()
	sid, batch := w.sid, w.batch
	if b, ok := w.batchOf[ev.TrackID]; ok {
		batch = b
	}
	w.mu.Unlock()
	select {
	case w.reports <- waveReport{sid, batch, ev}:
	default:
		log.Printf("My Wave report %s dropped: too many waiting", ev.Type)
	}
}

type waveReport struct {
	sid, batch string
	ev         yandex.WaveEvent
}

// send delivers the wave's reports in order until the app stops.
func (w *wave) send() {
	for {
		select {
		case <-w.d.ctx.Done():
			return
		case r := <-w.reports:
			err := w.d.client(w.d.readToken()).WaveFeedback(w.d.ctx, r.sid, r.batch, r.ev)
			if err != nil && w.d.ctx.Err() == nil {
				log.Printf("My Wave report %s: %v", r.ev.Type, err)
			}
		}
	}
}

// startWave plays My Wave in a new session, replacing whatever the app was playing.
func (d *daemon) startWave() {
	w := newWave(d)
	d.mu.Lock()
	d.wave = w
	d.mu.Unlock()
	d.st.start(w, w.moved)
}

// waveActive is whether My Wave is what the app is playing.
func (d *daemon) waveActive() bool {
	d.mu.Lock()
	w := d.wave
	d.mu.Unlock()
	return w != nil && d.st.active()
}
