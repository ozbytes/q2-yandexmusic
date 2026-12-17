package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func (r *rig) token() string {
	b, _ := os.ReadFile(filepath.Join(r.dir, "token"))
	return strings.TrimSpace(string(b))
}

func withToken(tok string) func(r *rig) {
	return func(r *rig) { os.WriteFile(filepath.Join(r.dir, "token"), []byte(tok), 0o600) }
}

// No token: the QR page gets a code, and once it is entered on the phone the app is signed in.
func TestSignInFlow(t *testing.T) {
	r := newRig(t, nil, nil)
	waitFor(t, "a code on the QR page", func() bool { return r.stateFile()["qr"] != "" })
	kv := r.stateFile()
	// The code goes on Q2 Pod's PIN line, its largest text; the note, in small grey, says what to do.
	if kv["addr"] != "ya.ru/device" || kv["pin"] != "code0001" || kv["note"] != "Enter the PIN on that page" {
		t.Fatalf("state %v", kv)
	}
	if n, _ := strconv.Atoi(kv["qrsize"]); n < 21 || n > 49 {
		t.Fatalf("qrsize %s", kv["qrsize"])
	}
	r.f.approve()
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	if r.token() != fakeToken {
		t.Fatalf("token file %q", r.token())
	}
	if a := r.d.account(); a.Name != "Test User" || !a.HasPlus {
		t.Fatalf("account %+v", a)
	}
	// The user is usually still on the QR page: it says they are signed in, rather than falling
	// back to Q2 Pod's own "Connect the Q2 to Wi-Fi", which it shows whenever addr is empty.
	waitFor(t, "the QR page saying signed in", func() bool {
		kv := r.stateFile()
		return kv["note"] == "Signed in. Go back to the menu" && kv["pin"] == "" && kv["addr"] == "ya.ru/device" &&
			kv["qr"] != "" && kv["hold"] == "0"
	})
}

// While the first code is on its way, addr is set without a QR code, so the QR page says "No code
// yet, Wait a moment" instead of Q2 Pod's "Connect the Q2 to Wi-Fi".
func TestGettingCodeState(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.holdCodes = gate })
	defer close(gate)
	r := newRig(t, f, nil)
	waitFor(t, "the waiting state", func() bool {
		kv := r.stateFile()
		return kv["addr"] != "" && kv["qr"] == ""
	})
}

// Without Wi-Fi, addr is empty, so the QR page shows Q2 Pod's own "Connect the Q2 to Wi-Fi".
func TestNoNetworkState(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.offline = true })
	r := newRig(t, f, nil)
	waitFor(t, "no address", func() bool {
		kv := r.stateFile()
		_, has := kv["addr"]
		return has && kv["addr"] == "" && kv["qr"] == "" && r.d.authState() == authSignedOut
	})
}

// A code that runs out is replaced on the QR page without a restart.
func TestCodeRenewed(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.expireNext = true })
	r := newRig(t, f, nil)
	waitFor(t, "a second code", func() bool { return f.codeCount() >= 2 })
	waitFor(t, "the second code shown", func() bool { return r.stateFile()["pin"] == "code0002" })
}

// Without Wi-Fi a saved sign-in is kept and comes back once Yandex can be reached again.
func TestOfflineKeepsToken(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.offline = true })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "offline", func() bool { return r.d.authState() == authOffline })
	if r.token() != fakeToken {
		t.Fatal("token changed while offline")
	}
	f.set(func(f *fakeYandex) { f.offline = false })
	waitFor(t, "signed in again", func() bool { return r.d.authState() == authOK })
	if f.codeCount() != 0 {
		t.Fatal("asked for a sign-in code although the token was good")
	}
}

// Yandex refusing the token asks for a new sign-in, keeping the old file until a new one comes.
func TestExpiredToken(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unauthorized = true })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "expired", func() bool { return r.d.authState() == authExpired })
	if r.token() != fakeToken {
		t.Fatal("token file removed")
	}
	waitFor(t, "a code for signing in again", func() bool { return r.stateFile()["qr"] != "" })
}

// Signed in, but Yandex doesn't serve where the Q2 connects from: say so, keep the token, and
// recover once it does.
func TestRegionUnavailable(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.serviceAvailable = false })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "region", func() bool { return r.d.authState() == authRegion })
	if r.token() != fakeToken || f.codeCount() != 0 {
		t.Fatal("the sign-in was dropped for a region refusal")
	}
	f.set(func(f *fakeYandex) { f.serviceAvailable = true })
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
}

// A token file written by hand, with spaces and a newline, works, and never reaches the status file.
func TestTokenTrimmedNotInState(t *testing.T) {
	f := newFakeYandex(t)
	r := newRig(t, f, withToken("  "+fakeToken+"\n"))
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	f.mu.Lock()
	seen := f.auths[0]
	f.mu.Unlock()
	if seen != "OAuth "+fakeToken {
		t.Fatalf("Authorization %q", seen)
	}
	b, _ := os.ReadFile(r.state)
	if strings.Contains(string(b), fakeToken) {
		t.Fatal("the token is in the status file")
	}
}

func TestSignOut(t *testing.T) {
	r := newRig(t, nil, withToken(fakeToken))
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	if err := r.d.signOut(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, "token")); !os.IsNotExist(err) {
		t.Fatal("token file still there")
	}
	waitFor(t, "a code after signing out", func() bool { return r.stateFile()["qr"] != "" })
}

// Stopping while a request to Yandex is under way leaves no status file behind: the sign-in loop
// ends before the file is removed, so its last write can't bring the file back.
func TestStateRemovedOnStop(t *testing.T) {
	f := newFakeYandex(t)
	gate := make(chan struct{})
	f.set(func(f *fakeYandex) { f.holdCodes = gate })
	r := newRig(t, f, nil)
	waitFor(t, "the status file", func() bool { _, err := os.Stat(r.state); return err == nil })
	r.d.shutdown()
	r.waitDone(t, "after shutdown")
	close(gate)
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(r.state); !os.IsNotExist(err) {
		t.Fatalf("status file left after stopping: %v", err)
	}
}

// Back on Wi-Fi with the menu open, the sign-in comes back within moments, not after the long wait
// between checks: the open menu has the app ask Yandex again.
func TestMenuRechecksOffline(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.offline = true })
	r := newRig(t, f, func(r *rig) {
		withToken(fakeToken)(r)
		codeRetry = time.Hour // only the menu can bring the next check sooner
	})
	waitFor(t, "offline", func() bool { return r.d.authState() == authOffline })
	f.set(func(f *fakeYandex) { f.offline = false })
	waitFor(t, "signed in again", func() bool {
		ask(t, r.sock, "menu")
		return r.d.authState() == authOK
	})
}

// The same without a saved sign-in: once Wi-Fi is back, the menu has a code fetched for the QR page.
func TestMenuRechecksNoNetworkCode(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.offline = true })
	r := newRig(t, f, func(r *rig) { codeRetry = time.Hour })
	waitFor(t, "no network", func() bool {
		r.d.mu.Lock()
		defer r.d.mu.Unlock()
		return r.d.code.noNetwork && r.d.auth == authSignedOut
	})
	f.set(func(f *fakeYandex) { f.offline = false })
	waitFor(t, "a code on the QR page", func() bool {
		ask(t, r.sock, "menu")
		return r.stateFile()["qr"] != ""
	})
}
