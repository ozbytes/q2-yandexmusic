package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shape is each row as "kind uri title", for comparing menus.
func shape(rows [][]string) string {
	var out []string
	for _, r := range rows {
		out = append(out, r[0]+" "+r[1]+" "+r[2])
	}
	return strings.Join(out, " | ")
}

func TestMenuSignedOut(t *testing.T) {
	r := newRig(t, nil, nil)
	waitFor(t, "signed out", func() bool { return r.d.authState() == authSignedOut })
	status, msg, rows := ask(t, r.sock, "menu")
	want := "remote  Sign In from Your Phone | action language Language: English | action stop Stop Yandex Music"
	if status != "ok" || msg != "refresh" || shape(rows) != want {
		t.Fatalf("status %s msg %s rows %s", status, msg, shape(rows))
	}
	if rows[0][3] != "Press to show the code" {
		t.Fatalf("subtitle %q", rows[0][3])
	}
}

// Entering the code on the phone while the menu is open changes it without leaving the page.
func TestMenuAfterSignIn(t *testing.T) {
	r := newRig(t, nil, nil)
	waitFor(t, "a code", func() bool { return r.stateFile()["qr"] != "" })
	r.f.approve()
	waitFor(t, "the menu signed in", func() bool {
		_, _, rows := ask(t, r.sock, "menu")
		return len(rows) > 0 && rows[0][0] == "search"
	})
	_, msg, rows := ask(t, r.sock, "menu")
	if msg != "refresh" || shape(rows) != signedInMenu {
		t.Fatalf("msg %s rows %s", msg, shape(rows))
	}
	_, _, rows = ask(t, r.sock, "settings")
	if shape(rows) != "info  Test User | action quality Quality: Lossless (FLAC) | action language Language: English | action signout Sign Out" ||
		rows[0][3] != "Plus" {
		t.Fatalf("settings %s / %q", shape(rows), rows[0][3])
	}
}

func TestMenuNoPlus(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.plus = false })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	_, _, rows := ask(t, r.sock, "settings")
	if rows[0][3] != "No Plus subscription" || rows[1][2] != "Quality: High (MP3 320)" {
		t.Fatalf("rows %s / %q", shape(rows), rows[0][3])
	}
}

func TestLanguageSwitch(t *testing.T) {
	r := newRig(t, nil, nil)
	status, msg, _ := ask(t, r.sock, "language")
	if status != "ok" || msg != "Язык: русский" {
		t.Fatalf("status %s msg %q", status, msg)
	}
	if b, _ := os.ReadFile(filepath.Join(r.dir, "language")); strings.TrimSpace(string(b)) != "ru" {
		t.Fatalf("language file %q", b)
	}
	_, _, rows := ask(t, r.sock, "menu")
	if last := rows[len(rows)-1]; last[2] != "Остановить Яндекс Музыку" {
		t.Fatalf("stop row %q", last)
	}
	if lang := rows[len(rows)-2]; lang[2] != "Язык: русский" {
		t.Fatalf("language row %q", lang)
	}
	if _, msg, _ := ask(t, r.sock, "language"); msg != "Language: English" {
		t.Fatalf("back to English: %q", msg)
	}
}

// The QR page's note follows the language too.
func TestCodeNoteInRussian(t *testing.T) {
	r := newRig(t, nil, func(r *rig) { writeLang(r.dir, langRU) })
	waitFor(t, "a Russian note", func() bool { return r.stateFile()["note"] == "Введите PIN на этой странице" })
}

func TestSignOutOp(t *testing.T) {
	r := newRig(t, nil, withToken(fakeToken))
	waitFor(t, "signed in", func() bool { return r.d.authState() == authOK })
	if _, msg, _ := ask(t, r.sock, "signout"); msg != "Signed out" {
		t.Fatalf("msg %q", msg)
	}
	if _, _, rows := ask(t, r.sock, "menu"); rows[0][0] != "remote" {
		t.Fatalf("rows %s", shape(rows))
	}
}

func TestMenuExpired(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.unauthorized = true })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "expired", func() bool { return r.d.authState() == authExpired })
	_, _, rows := ask(t, r.sock, "menu")
	want := "info  Your sign-in has expired | remote  Sign In Again | action language Language: English | action stop Stop Yandex Music"
	if shape(rows) != want {
		t.Fatalf("rows %s", shape(rows))
	}
}

func TestMenuOffline(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.offline = true })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "offline", func() bool { return r.d.authState() == authOffline })
	_, _, rows := ask(t, r.sock, "menu")
	want := "info  Can't reach Yandex Music | action language Language: English | action stop Stop Yandex Music"
	if shape(rows) != want || rows[0][3] != "Check the Q2's Wi-Fi" {
		t.Fatalf("rows %s", shape(rows))
	}
}

func TestMenuRegion(t *testing.T) {
	f := newFakeYandex(t)
	f.set(func(f *fakeYandex) { f.serviceAvailable = false })
	r := newRig(t, f, withToken(fakeToken))
	waitFor(t, "region", func() bool { return r.d.authState() == authRegion })
	_, _, rows := ask(t, r.sock, "menu")
	want := "info  Yandex Music isn't available here | action signout Sign Out | action language Language: English | action stop Stop Yandex Music"
	if shape(rows) != want || rows[0][3] != "It needs Yandex Plus, or a supported country" {
		t.Fatalf("rows %s / %q", shape(rows), rows[0][3])
	}
}

func TestCaps(t *testing.T) {
	r := newRig(t, nil, nil)
	_, msg, rows := ask(t, r.sock, "caps")
	var ops []string
	for _, row := range rows {
		ops = append(ops, row[1])
	}
	if msg != version || strings.Join(ops, ",") != "caps,menu,settings,wavesettings,waveset,tracks,playlists,albums,artists,artist,artistalbums,play,search,found,goto,wave,song,like,unlike,dislike,save,savesong,unqueue,retry,retryall,clearqueue,downloads,saved,pick,tick,tickall,unpick,todelete,deletepicked,books,book,bookfound,savebook,savedbooks,pickbooks,tickbook,quality,language,signout,stop" {
		t.Fatalf("message %s, ops %v", msg, ops)
	}
}
