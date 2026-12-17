package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/qr"
	"github.com/ozbytes/q2-yandexmusic/internal/yandex"
)

// The sign-in, as last found. The menu shows it without asking Yandex each time.
const (
	authUnknown   = iota // not checked yet
	authSignedOut        // no token: a code is on the QR page
	authOK               // signed in, and Yandex serves where the Q2 connects from
	authExpired          // Yandex refused the saved token: a code is on the QR page
	authOffline          // Yandex couldn't be reached: the token is kept and checked again
	authRegion           // signed in, but Yandex Music isn't available where the Q2 connects from
)

// transport carries every request to Yandex; nil is the app's own TLS roots. Tests answer for
// Yandex instead.
var transport http.RoundTripper

// codeRetry is how long to wait before asking Yandex again after it couldn't be reached, or said
// the service isn't available here.
var codeRetry = 30 * time.Second

// offlineRecheck is how often the open menu has the app ask Yandex again while it couldn't be
// reached, so the sign-in comes back moments after the Q2 joins Wi-Fi rather than up to codeRetry
// later.
var offlineRecheck = 5 * time.Second

// deviceName is how the user's Yandex ID lists the Q2 among signed-in devices.
const deviceName = "Shanling Q2"

func (d *daemon) authState() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.auth
}

func (d *daemon) account() yandex.Account {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.acct
}

func (d *daemon) setAuth(state int, acct yandex.Account) {
	d.mu.Lock()
	changed := d.auth != state
	d.auth, d.acct = state, acct
	d.mu.Unlock()
	if changed {
		log.Printf("sign-in: %s", authNames[state])
		if d.dl != nil {
			d.dl.poke() // a queue waiting for the sign-in looks again
		}
	}
	d.writeState()
}

var authNames = map[int]string{authUnknown: "unknown", authSignedOut: "signed out", authOK: "signed in",
	authExpired: "expired", authOffline: "offline", authRegion: "not available in this region"}

func (d *daemon) tokenPath() string { return filepath.Join(d.dir, "token") }

// readToken is the saved token, trimmed, as a file written by hand may have spaces or a newline.
func (d *daemon) readToken() string {
	b, _ := os.ReadFile(d.tokenPath())
	return strings.TrimSpace(string(b))
}

func (d *daemon) client(token string) *yandex.Client {
	return yandex.New(token, d.language().code(), transport)
}

// signOut pauses and clears what the app played, empties the download queue (the songs already
// saved stay: they are the user's files), removes the saved token and starts a new sign-in.
func (d *daemon) signOut() error {
	d.clearStream()
	d.dl.clear()
	d.dl.writeNow()
	d.mu.Lock()
	d.wave, d.likes = nil, likeState{}
	d.lists.clear()
	d.covers.reset() // the account's covers go with its lists
	d.picks.clear()  // and anything ticked for deleting
	d.bookQuery = "" // and the last book search
	d.mu.Unlock()
	if err := os.Remove(d.tokenPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	d.setAuth(authSignedOut, yandex.Account{})
	d.poke()
	return nil
}

// poke wakes the sign-in loop, to look at the token again.
func (d *daemon) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// wait sleeps for dur, returning early with true when poked, and false when the app is stopping.
func (d *daemon) wait(dur time.Duration) (poked, ok bool) {
	t := time.NewTimer(dur)
	defer t.Stop()
	select {
	case <-d.quit:
		return false, false
	case <-d.wake:
		return true, true
	case <-t.C:
		return false, true
	}
}

// markTried notes that the sign-in loop is asking Yandex now.
func (d *daemon) markTried() {
	d.mu.Lock()
	d.tried = time.Now()
	d.mu.Unlock()
}

// recheckOffline wakes the sign-in loop when Yandex couldn't be reached and the last try is
// offlineRecheck old. The menu calls it on every refresh, so the Q2 joining Wi-Fi shows there
// within moments, without stopping the app.
func (d *daemon) recheckOffline() {
	d.mu.Lock()
	signingIn := d.auth == authSignedOut || d.auth == authExpired
	unreachable := d.auth == authOffline || signingIn && d.code.noNetwork
	due := time.Since(d.tried) >= offlineRecheck
	d.mu.Unlock()
	if unreachable && due {
		d.poke()
	}
}

// authLoop keeps the sign-in current for as long as the app runs: it checks a saved token, and
// without a good one keeps a fresh code on the QR page until the user enters it on their phone.
func (d *daemon) authLoop() {
	for {
		token := d.readToken()
		if token != "" {
			d.markTried()
			acct, err := d.client(token).Account(d.ctx)
			if d.ctx.Err() != nil {
				return // stopping: the request was cut short, nothing to report
			}
			switch {
			case err == nil && acct.ServiceAvailable:
				d.setAuth(authOK, acct)
				if _, ok := d.wait(24 * time.Hour); !ok {
					return
				}
				continue
			case err == nil, errors.Is(err, yandex.ErrRegion):
				d.setAuth(authRegion, acct)
			case errors.Is(err, yandex.ErrUnauthorized):
				d.setAuth(authExpired, yandex.Account{})
				if !d.signIn() {
					return
				}
				continue
			default:
				log.Printf("sign-in check: %v", err)
				d.setAuth(authOffline, yandex.Account{})
			}
			if _, ok := d.wait(codeRetry); !ok {
				return
			}
			continue
		}
		if d.authState() != authExpired {
			d.setAuth(authSignedOut, yandex.Account{})
		}
		if !d.signIn() {
			return
		}
	}
}

// signIn shows codes until one is entered and its token saved (true), or the app stops (false).
// A code that runs out is replaced; while Yandex can't be reached, it tries again every codeRetry.
func (d *daemon) signIn() bool {
	c := d.client("")
	for {
		d.markTried()
		code, err := c.RequestCode(d.ctx, d.deviceID, deviceName)
		if d.ctx.Err() != nil {
			return false // stopping: the request was cut short, nothing to report
		}
		if err != nil {
			log.Printf("sign-in code: %v", err)
			d.setCode(nil, true)
			if poked, ok := d.wait(codeRetry); !ok || poked {
				return ok
			}
			continue
		}
		// A wake the menu sent while Yandex couldn't be reached is spent: left waiting, it would
		// replace this code at once.
		select {
		case <-d.wake:
		default:
		}
		d.setCode(&code, false)
		expires := time.Now().Add(code.ExpiresIn)
		for time.Now().Before(expires) {
			poked, ok := d.wait(code.Interval)
			if !ok {
				return false
			}
			if poked {
				d.setCode(nil, false)
				return true
			}
			token, err := c.PollToken(d.ctx, code)
			if d.ctx.Err() != nil {
				return false
			}
			if errors.Is(err, yandex.ErrPending) {
				continue
			}
			if errors.Is(err, yandex.ErrCodeExpired) {
				break
			}
			if err != nil {
				log.Printf("sign-in poll: %v", err) // a dropped connection: keep the code, ask again
				continue
			}
			if err := q2.WriteFile(d.tokenPath(), []byte(token+"\n")); err != nil {
				// ponytail: the approval is lost and a new code shown; keeping the token in memory
				// for this run and saving it again later would spare the user signing in twice.
				log.Printf("saving the sign-in: %v", err)
				break
			}
			d.mu.Lock()
			d.code.done = true // the QR page now says signed in (writeState)
			d.mu.Unlock()
			return true
		}
	}
}

// signinCode is what the QR page shows while signing in.
type signinCode struct {
	url, user  string // the verification URL and the code to type there
	noNetwork  bool   // the last request for a code couldn't reach Yandex
	done       bool   // the code was entered: the QR page says signed in
	qrHex      string
	qrSize     int
	haveQRFor  string
	hasPayload bool
}

// setCode records the code the QR page should show (nil while there is none) and rewrites the
// status file. The QR image is made once per URL.
func (d *daemon) setCode(code *yandex.DeviceCode, noNetwork bool) {
	d.mu.Lock()
	s := &d.code
	s.noNetwork = noNetwork
	s.hasPayload = code != nil
	s.done = false
	if code != nil {
		s.url, s.user = code.VerificationURL, code.UserCode
		if s.haveQRFor != s.url {
			s.haveQRFor, s.qrHex, s.qrSize = s.url, "", 0
			if c, err := qr.Encode([]byte(s.url)); err == nil && c.Size <= 49 {
				s.qrHex, s.qrSize = c.Hex(), c.Size
			}
		}
	}
	d.mu.Unlock()
	d.writeState()
}

// signinAddr is the QR page's address while no code is showing yet: any non-empty addr makes Q2 Pod
// say "No code yet, Wait a moment" rather than "Connect the Q2 to Wi-Fi".
const signinAddr = "ya.ru/device"

// writeState is what Q2 Pod reads: whether to hold standby off, and the QR page's fields. Q2 Pod
// draws the code and our note only when addr is set and the QR is whole; with addr empty it says
// "Connect the Q2 to Wi-Fi", and with addr but no QR "No code yet". The token is never in it.
func (d *daemon) writeState() {
	saving := d.dl != nil && d.dl.downloading() // asked before d.mu is taken: the queue never waits on it
	d.mu.Lock()
	kv := map[string]string{"hold": "0", "version": version}
	if d.st != nil && d.st.busy() || saving {
		kv["hold"] = "1" // a song is downloading, for the stream or the queue: Q2 Pod holds standby off
	}
	s := d.code
	signingIn := d.auth == authSignedOut || d.auth == authExpired
	switch {
	case signingIn && s.hasPayload && !s.done, s.hasPayload && s.done && (d.auth == authOK || d.auth == authRegion):
		// The code, or once it was entered the same page saying so: the user is usually still
		// looking at it when the phone finishes.
		kv["addr"] = strings.TrimPrefix(strings.TrimPrefix(s.url, "https://"), "http://")
		kv["qr"], kv["qrsize"] = s.qrHex, fmt.Sprint(s.qrSize)
		// The code goes on the PIN line, the page's largest text (24 px, white), so it is easy to
		// read; Q2 Pod spaces only a 6-digit PIN, so Yandex's 8 characters show as they are.
		kv["pin"], kv["note"] = s.user, d.lang.t("code_note")
		if s.done {
			kv["pin"], kv["note"] = "", d.lang.t("signed_in")
		}
	case signingIn && s.noNetwork:
		kv["addr"] = ""
	case signingIn:
		kv["addr"] = signinAddr
	}
	d.mu.Unlock()
	if err := d.state.Write(kv); err != nil {
		log.Printf("status file: %v", err)
	}
}

// randomID is n lowercase letters and digits, for the device id Yandex keeps for this sign-in.
func randomID(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		b[i] = alphabet[k.Int64()]
	}
	return string(b)
}

// ctxUntil is a context that ends when quit closes.
func ctxUntil(quit <-chan struct{}) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-quit; cancel() }()
	return ctx
}
