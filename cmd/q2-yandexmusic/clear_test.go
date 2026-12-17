package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// firmware stands in for Q2 Pod's sleep timer: it takes the app's .sleep request, as Q2 Pod does
// on its poll, and remembers what was asked.
type firmware struct {
	mu    sync.Mutex
	asked []string
}

func (r *rig) sleepPath() string { return strings.TrimSuffix(r.state, ".state") + ".sleep" }

func runFirmware(t *testing.T, r *rig) *firmware {
	fw := &firmware{}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if b, err := os.ReadFile(r.sleepPath()); err == nil {
				os.Remove(r.sleepPath())
				fw.mu.Lock()
				fw.asked = append(fw.asked, strings.TrimSpace(string(b)))
				fw.mu.Unlock()
			}
		}
	}()
	return fw
}

func (fw *firmware) paused() []string {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	return append([]string(nil), fw.asked...)
}

// pausedNow checks the request was a pause at about now.
func pausedNow(t *testing.T, fw *firmware) {
	t.Helper()
	got := fw.paused()
	if len(got) != 1 || !strings.HasPrefix(got[0], "until ") {
		t.Fatalf("sleep requests %v", got)
	}
	at, _ := strconv.ParseInt(strings.TrimPrefix(got[0], "until "), 10, 64)
	if d := time.Now().Unix() - at; d < 0 || d > 5 {
		t.Fatalf("pause at %d, %d s from now", at, d)
	}
}

func (r *rig) streamGone() bool {
	_, err := os.Stat(filepath.Join(r.dir, "stream"))
	return os.IsNotExist(err)
}

// Signing out pauses playback and deletes every streamed song.
func TestSignOutClearsStream(t *testing.T) {
	r := streamRig(t, nil)
	fw := runFirmware(t, r)
	ask(t, r.sock, "wave")
	r.play(t, 0)
	if err := r.d.signOut(); err != nil {
		t.Fatal(err)
	}
	pausedNow(t, fw)
	if !r.streamGone() {
		t.Fatal("streamed songs left after signing out")
	}
	if _, err := os.Stat(r.d.st.play); !os.IsNotExist(err) {
		t.Fatalf(".play left: %v", err)
	}
}

// Stop Yandex Music pauses playback and deletes every streamed song before the app ends.
func TestStopClearsStream(t *testing.T) {
	r := streamRig(t, nil)
	fw := runFirmware(t, r)
	ask(t, r.sock, "wave")
	r.play(t, 0)
	if _, msg, _ := ask(t, r.sock, "stop"); msg != "Yandex Music stopped" {
		t.Fatalf("msg %q", msg)
	}
	r.waitDone(t, "after stop")
	pausedNow(t, fw)
	if !r.streamGone() {
		t.Fatal("streamed songs left after stopping")
	}
}

// Q2 Pod stopping the app itself (USB storage, a restart) keeps the songs and doesn't pause.
func TestTermKeepsStream(t *testing.T) {
	r := streamRig(t, nil)
	fw := runFirmware(t, r)
	ask(t, r.sock, "wave")
	waitFor(t, "a song", func() bool { return r.hasSong("001 - ") })
	r.d.shutdown()
	r.waitDone(t, "after TERM")
	if r.streamGone() || len(fw.paused()) != 0 {
		t.Fatalf("stream gone %v, pauses %v", r.streamGone(), fw.paused())
	}
}

// On firmware without sleep timers nothing takes the request: clearing still finishes, and the
// request is withdrawn.
func TestClearWithoutFirmware(t *testing.T) {
	sleepWait = 300 * time.Millisecond
	defer func() { sleepWait = 3 * time.Second }()
	r := streamRig(t, nil)
	ask(t, r.sock, "wave")
	waitFor(t, "a song", func() bool { return r.hasSong("001 - ") })
	start := time.Now()
	if err := r.d.signOut(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	if _, err := os.Stat(r.sleepPath()); !os.IsNotExist(err) || !r.streamGone() {
		t.Fatalf(".sleep left (%v) or stream left (%v)", err, !r.streamGone())
	}
}

// At start, sessions left behind are deleted, but not one the Q2 is still playing from.
func TestStartSweepsOldStream(t *testing.T) {
	var old, playing string
	newRig(t, nil, func(r *rig) {
		old, playing = filepath.Join(r.dir, "stream", "100"), filepath.Join(r.dir, "stream", "200")
		for _, d := range []string{old, playing} {
			os.MkdirAll(d, 0o755)
			os.WriteFile(filepath.Join(d, "001 - Song [1].mp3"), []byte("x"), 0o644)
		}
		base := strings.TrimSuffix(r.state, ".state")
		os.WriteFile(base+".playing", []byte(filepath.ToSlash(playing)+"/001 - Song [1].mp3\n"), 0o644)
	})
	waitFor(t, "the old session swept", func() bool { _, err := os.Stat(old); return os.IsNotExist(err) })
	if _, err := os.Stat(playing); err != nil {
		t.Fatalf("the session playing was deleted: %v", err)
	}
}
