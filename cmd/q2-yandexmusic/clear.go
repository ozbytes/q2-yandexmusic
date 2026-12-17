package main

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
)

// sleepWait is how long clearStream waits for Q2 Pod to take its pause request; Q2 Pod reads it
// every half second while the app runs. Tests shorten it.
var sleepWait = 3 * time.Second

// clearStream ends what the app plays, for Sign Out and Stop: it asks Q2 Pod to pause playback
// now, through the sleep timer card apps have (q2-pod's docs/librespot.md, firmware 1.6.0 and
// later), waits for Q2 Pod to take the request, then stops the session and deletes every streamed
// song. Files saved to the card for good are elsewhere and untouched.
// ponytail: the pause is of whatever plays, as Q2 Pod's timer pauses the player whatever its queue;
// the app can't tell for sure the queue is still its own, as .playing stops changing once another
// queue plays.
func (d *daemon) clearStream() {
	sleep := d.base + ".sleep"
	// Q2 Pod compares the time with its own clock (time()), so the raw clock, not tlsroots'.
	if err := q2.WriteFile(sleep, []byte("until "+strconv.FormatInt(time.Now().Unix(), 10)+"\n")); err != nil {
		log.Printf("asking Q2 Pod to pause: %v", err)
	}
	for end := time.Now().Add(sleepWait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(sleep); os.IsNotExist(err) {
			break // taken: Q2 Pod paused, or let the request go
		}
	}
	os.Remove(sleep) // never taken (older firmware): withdrawn, so it can't pause later
	d.st.stop()
	if err := os.RemoveAll(d.st.root); err != nil {
		log.Printf("deleting streamed songs: %v", err)
	}
}

// sweepStream deletes the sessions an earlier run left on the card (Q2 Pod stopped the app, or a
// session ended by itself), all but one the Q2 may still be playing from, at the app's start.
func (d *daemon) sweepStream() {
	b, _ := os.ReadFile(d.st.playing)
	playing := filepath.ToSlash(strings.TrimSpace(string(b)))
	olds, _ := os.ReadDir(d.st.root)
	for _, o := range olds {
		dir := filepath.Join(d.st.root, o.Name())
		if playing != "" && strings.HasPrefix(playing, filepath.ToSlash(dir)+"/") {
			continue
		}
		os.RemoveAll(dir)
	}
}
