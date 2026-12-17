package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWaveSettingsFile(t *testing.T) {
	dir := t.TempDir()
	if s := readWaveSettings(dir); len(s.seeds()) != 1 {
		t.Fatalf("no file: %v", s)
	}
	want := waveSettings{"occasion": "workout", "character": "discover", "mood": "calm", "language": "not-russian"}
	if err := writeWaveSettings(dir, want); err != nil {
		t.Fatal(err)
	}
	if got := readWaveSettings(dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip %v", got)
	}
	// Written by hand: spaces and Windows line ends are fine, an unknown value is Any.
	os.WriteFile(filepath.Join(dir, "wave"), []byte(" mood = calm \r\nlanguage=klingon\n"), 0o644)
	if got := readWaveSettings(dir); got["mood"] != "calm" || got["language"] != "" || got["occasion"] != "" {
		t.Fatalf("by hand %v", got)
	}
}

func TestWaveSeeds(t *testing.T) {
	for _, c := range []struct {
		s    waveSettings
		want []string
	}{
		{waveSettings{}, []string{"user:onyourwave"}},
		{waveSettings{"occasion": "workout", "mood": "calm", "character": "discover", "language": "not-russian"},
			[]string{"activity:workout", "settingDiversity:discover", "settingMoodEnergy:calm", "settingLanguage:not-russian"}},
		{waveSettings{"occasion": "relaxed"}, []string{"mood:relaxed"}},
		{waveSettings{"occasion": "dance"}, []string{"genre:dance"}},
	} {
		if got := c.s.seeds(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: seeds %q", c.s, got)
		}
	}
}

func TestNextWaveValue(t *testing.T) {
	v, seen := "", []string{}
	for range 4 {
		v = nextWaveValue("language", v)
		seen = append(seen, v)
	}
	if !reflect.DeepEqual(seen, []string{"russian", "not-russian", "without-words", ""}) {
		t.Fatalf("cycle %q", seen)
	}
}

func (f *fakeYandex) seedsSent() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.waveSeedsSent...)
}

// My Wave starts with the settings saved on the card.
func TestWaveStartsWithSettings(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	writeWaveSettings(r.dir, waveSettings{"mood": "calm"})
	ask(t, r.sock, "wave")
	waitFor(t, "a wave", func() bool { return len(f.seedsSent()) > 0 })
	if got := f.seedsSent()[0]; !reflect.DeepEqual(got, []string{"user:onyourwave", "settingMoodEnergy:calm"}) {
		t.Fatalf("seeds %q", got)
	}
}

// A wave Yandex forgets is started again with the settings it began with, not ones changed since.
func TestWaveKeepsItsSettings(t *testing.T) {
	f := newFakeYandex(t)
	r := streamRig(t, f)
	writeWaveSettings(r.dir, waveSettings{"mood": "calm"})
	ask(t, r.sock, "wave")
	waitFor(t, "a wave", func() bool { return len(f.seedsSent()) > 0 })
	waitFor(t, "three songs", func() bool { return r.hasSong("003 - ") })
	writeWaveSettings(r.dir, waveSettings{"mood": "sad"})
	f.set(func(f *fakeYandex) { f.unknownNext = true })
	for i := 0; i <= 5; i++ { // playing on has the app ask for more, and learn the session is gone
		waitFor(t, "the next song", func() bool { return len(r.songs()) > i })
		r.play(t, i)
	}
	waitFor(t, "a second session", func() bool { return len(f.seedsSent()) > 1 })
	if got := f.seedsSent()[1]; !reflect.DeepEqual(got, []string{"user:onyourwave", "settingMoodEnergy:calm"}) {
		t.Fatalf("seeds %q", got)
	}
}

const waveSettingsPage = "action wave Play My Wave | action waveset Occasion: Any | action waveset Character: Any | " +
	"action waveset Mood: Any | action waveset Language: Any"

func TestWaveSettingsPage(t *testing.T) {
	r := streamRig(t, nil)
	_, _, rows := ask(t, r.sock, "wavesettings")
	if shape(rows) != waveSettingsPage {
		t.Fatalf("%s", shape(rows))
	}
	for i, k := range waveKeys {
		if rows[i+1][4] != k {
			t.Fatalf("row %d context %q", i+1, rows[i+1][4])
		}
	}
}

// A press moves a setting to its next value, saves it and shows it, the message left empty so the
// mark moves at once.
func TestWaveSetCycles(t *testing.T) {
	r := streamRig(t, nil)
	ask(t, r.sock, "waveset", "mood")
	_, msg, _ := ask(t, r.sock, "waveset", "mood")
	if msg != "" || readWaveSettings(r.dir)["mood"] != "fun" {
		t.Fatalf("msg %q settings %v", msg, readWaveSettings(r.dir))
	}
	_, _, rows := ask(t, r.sock, "wavesettings")
	if rows[3][2] != "Mood: Cheerful" {
		t.Fatalf("row %q", rows[3][2])
	}
}

// A setting the card can't take says so, and the old value stays.
func TestWaveSetCantSave(t *testing.T) {
	r := streamRig(t, nil)
	os.Mkdir(filepath.Join(r.dir, "wave"), 0o755) // nothing can be written in its place
	status, msg, _ := ask(t, r.sock, "waveset", "language")
	if status == "ok" || msg != "Couldn't save the setting" {
		t.Fatalf("%s %q", status, msg)
	}
	_, _, rows := ask(t, r.sock, "wavesettings")
	if rows[4][2] != "Language: Any" {
		t.Fatalf("row %q", rows[4][2])
	}
}

// Signed out, the settings can still be chosen; only playing needs the sign-in.
func TestWaveSettingsSignedOut(t *testing.T) {
	r := newRig(t, nil, nil)
	waitFor(t, "signed out", func() bool { return r.d.authState() == authSignedOut })
	if _, _, rows := ask(t, r.sock, "wavesettings"); shape(rows) != waveSettingsPage {
		t.Fatalf("%s", shape(rows))
	}
	ask(t, r.sock, "waveset", "occasion")
	if readWaveSettings(r.dir)["occasion"] != "dance" {
		t.Fatalf("settings %v", readWaveSettings(r.dir))
	}
	if status, msg, _ := ask(t, r.sock, "wave"); status == "ok" || msg != "Sign in first" {
		t.Fatalf("%s %q", status, msg)
	}
}

// The menu's My Wave row names the settings in use, and the page names them in Russian too.
func TestMenuWaveSubtitle(t *testing.T) {
	r := streamRig(t, nil)
	writeWaveSettings(r.dir, waveSettings{"mood": "calm", "language": "without-words"})
	_, _, rows := ask(t, r.sock, "menu")
	if rows[1][2] != "My Wave" || rows[1][3] != "Calm · Wordless" || rows[2][1] != "wavesettings" {
		t.Fatalf("rows %q", rows[:3])
	}
	if got := readWaveSettings(r.dir).summary(langRU); got != "Спокойное · Без слов" {
		t.Fatalf("Russian %q", got)
	}
	if got := waveSettingRow(langRU, "occasion", "workout").Title; got != "Занятие: Тренируюсь" {
		t.Fatalf("Russian row %q", got)
	}
}

// While a wave plays, the My Wave row names the settings it plays with, not ones chosen since,
// which only the next wave uses.
func TestMenuNamesPlayingWave(t *testing.T) {
	r := streamRig(t, nil)
	writeWaveSettings(r.dir, waveSettings{"mood": "calm"})
	ask(t, r.sock, "wave")
	waitFor(t, "a song", func() bool { return r.hasSong("001 - ") })
	writeWaveSettings(r.dir, waveSettings{"mood": "sad"})
	if _, _, rows := ask(t, r.sock, "menu"); rows[1][3] != "Playing · Calm" {
		t.Fatalf("My Wave row %q", rows[1][3])
	}
}
