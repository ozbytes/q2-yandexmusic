package main

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
)

// ask sends one Q2SPOT/1 request, as the Q2's page does, and splits the reply into its header's
// status and message and its rows' fields.
func ask(t *testing.T, sock, op string, args ...string) (status, message string, rows [][]string) {
	t.Helper()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	line := strings.Join(append([]string{"1", op}, args...), "\t")
	if _, err := c.Write([]byte("Q2SPOT/1\n" + line + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	c.(*net.UnixConn).CloseWrite()
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) < 2 || lines[0] != "Q2SPOT/1" {
		t.Fatalf("reply %q", b)
	}
	head := strings.Split(lines[1], "\t")
	if len(head) != 4 {
		t.Fatalf("header %q", lines[1])
	}
	for _, l := range lines[2:] {
		rows = append(rows, strings.Split(l, "\t"))
	}
	return head[1], head[2], rows
}

type rig struct {
	d                *daemon
	f                *fakeYandex
	dir, sock, state string
	done             chan struct{}
	away             atomic.Bool  // the card is lent to USB storage, as cardReady tells the queue
	free             atomic.Int64 // the card's free bytes, as freeBytes tells the queue
}

// newRig starts the app with a temporary card folder, socket and status file, its requests going
// to f (a new fake when nil). prep runs before the start, to put files in place.
func newRig(t *testing.T, f *fakeYandex, prep func(r *rig)) *rig {
	t.Helper()
	if f == nil {
		f = newFakeYandex(t)
	}
	tmp := t.TempDir()
	r := &rig{f: f, dir: filepath.Join(tmp, "card", ".yandexmusic"), sock: filepath.Join(tmp, "b.sock"),
		state: filepath.Join(tmp, "q2-yandexmusic.state")}
	os.MkdirAll(r.dir, 0o755)
	q2Data = filepath.Join(tmp, "data") // the Q2's own settings: none, so the Q2 is in English
	t.Cleanup(func() { q2Data = "/mnt/data" })
	capsFile = filepath.Join(tmp, "q2-addon.caps") // none until a test writes it: firmware with no features
	t.Cleanup(func() { capsFile = "/tmp/q2-addon.caps" })
	playingFile = filepath.Join(tmp, "q2-playing") // absent: the Q2 plays no song from the card
	t.Cleanup(func() { playingFile = "/tmp/q2-playing" })
	// Set before prep, so a test can change them.
	transport, codeRetry, sleepWait, offlineRecheck = f, 100*time.Millisecond, 300*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() {
		transport, codeRetry, sleepWait, offlineRecheck = nil, 30*time.Second, 3*time.Second, 5*time.Second
	})
	if prep != nil {
		prep(r)
	}
	// The card is the test's folder: there, with plenty of room, until a test says otherwise. A
	// stalled queue tries again soon.
	r.free.Store(1 << 40)
	cardReady = func() bool { return !r.away.Load() }
	freeBytes = func(string) (int64, error) { return r.free.Load(), nil }
	retryIn = 50 * time.Millisecond
	t.Cleanup(func() { cardReady, freeBytes, retryIn = q2.CardMounted, q2.FreeBytes, 30*time.Second })
	r.launch(t)
	return r
}

// launch starts the app on the rig's folders and waits until it answers. The app is stopped when
// the test ends.
func (r *rig) launch(t *testing.T) {
	t.Helper()
	d, done := start(r.dir, r.state, r.sock), make(chan struct{})
	r.d, r.done = d, done
	go func() { d.run(); close(done) }()
	t.Cleanup(func() {
		d.shutdown()
		<-done
	})
	end := time.Now().Add(5 * time.Second)
	for {
		if c, err := net.Dial("unix", r.sock); err == nil {
			c.Close()
			return
		}
		if time.Now().After(end) {
			t.Fatal("the app never answered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// caps writes Q2 Pod's capability file, words as Q2 Pod writes them, on one line.
func (r *rig) caps(words string) {
	os.WriteFile(capsFile, []byte(words+"\n"), 0o644)
}

// artDir is where Q2 Pod looks for the page's covers: /tmp/q2-yandexmusic.art on the Q2.
func (r *rig) artDir() string { return strings.TrimSuffix(r.state, ".state") + ".art" }

// stateFile is the status file as key=value pairs; empty while it doesn't exist.
func (r *rig) stateFile() map[string]string {
	kv := map[string]string{}
	b, _ := os.ReadFile(r.state)
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			kv[k] = v
		}
	}
	return kv
}

// waitFor polls cond every 20 ms until it holds, failing the test after 10 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *rig) waitDone(t *testing.T, what string) {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("not stopped: %s", what)
	}
}

// An op the app doesn't know, such as one a newer firmware sends, is refused and the app stays up.
func TestUnknownOp(t *testing.T) {
	r := newRig(t, nil, nil)
	if status, _, _ := ask(t, r.sock, "bogus", "x"); status != "unsupported" {
		t.Fatalf("status %s", status)
	}
	if status, _, _ := ask(t, r.sock, "menu"); status != "ok" {
		t.Fatalf("menu after an unknown op: %s", status)
	}
}

func TestStopOp(t *testing.T) {
	r := newRig(t, nil, nil)
	status, msg, _ := ask(t, r.sock, "stop")
	if status != "ok" || msg != "Yandex Music stopped" {
		t.Fatalf("status %s, message %s", status, msg)
	}
	r.waitDone(t, "after stop")
	if _, err := os.Stat(r.sock); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}
}

// A TERM calls shutdown; a second one, or a stop op racing it, must not panic.
func TestShutdownRemovesSocket(t *testing.T) {
	r := newRig(t, nil, nil)
	r.d.shutdown()
	r.d.shutdown()
	r.waitDone(t, "after shutdown")
	if _, err := os.Stat(r.sock); !os.IsNotExist(err) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func TestIdle(t *testing.T) {
	idleFor = 300 * time.Millisecond
	defer func() { idleFor = 15 * time.Minute }()
	r := newRig(t, nil, nil)
	r.waitDone(t, "when idle")
}

// When the socket can't be made, run ends at once with the error, so main exits non-zero and the
// launcher restarts the app after its back-off, instead of the app idling unreachable.
func TestSocketFailure(t *testing.T) {
	tmp := t.TempDir()
	transport = newFakeYandex(t)
	defer func() { transport = nil }()
	d := start(tmp, filepath.Join(tmp, "s.state"), filepath.Join(tmp, "missing", "b.sock"))
	got := make(chan error, 1)
	go func() { got <- d.run() }()
	select {
	case err := <-got:
		if err == nil {
			t.Fatal("run returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still running without a socket")
	}
}

// A socket file left by a crash is replaced at the next start.
func TestStaleSocket(t *testing.T) {
	r := newRig(t, nil, func(r *rig) {
		if err := os.WriteFile(r.sock, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if status, _, _ := ask(t, r.sock, "menu"); status != "ok" {
		t.Fatalf("status %s", status)
	}
}
