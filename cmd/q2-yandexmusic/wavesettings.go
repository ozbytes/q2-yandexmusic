package main

import (
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
	"github.com/ozbytes/q2-yandexmusic/internal/q2spot"
)

// waveSettings are the user's My Wave settings, as Yandex's apps offer them: an occasion, which
// starts a wave of its own in place of the user's, and three that shape any wave (character, mood
// and language). Keys are waveKeys; a value is one of its setting's values, "" for Any.
type waveSettings map[string]string

// waveKeys are the settings in the order the page shows them.
var waveKeys = []string{"occasion", "character", "mood", "language"}

// waveValues are each setting's values in the order a press cycles them, Any ("") last, and the
// seed each adds to a new My Wave session (Yandex's /rotor/wave/settings, 2026-12-11).
var waveValues = map[string][][2]string{
	"occasion": {{"dance", "genre:dance"}, {"wake-up", "activity:wake-up"}, {"road-trip", "activity:road-trip"},
		{"work-background", "activity:work-background"}, {"workout", "activity:workout"},
		{"relaxed", "mood:relaxed"}, {"fall-asleep", "activity:fall-asleep"}},
	"character": {{"favorite", "settingDiversity:favorite"}, {"discover", "settingDiversity:discover"},
		{"popular", "settingDiversity:popular"}},
	"mood": {{"active", "settingMoodEnergy:active"}, {"fun", "settingMoodEnergy:fun"},
		{"calm", "settingMoodEnergy:calm"}, {"sad", "settingMoodEnergy:sad"}},
	"language": {{"russian", "settingLanguage:russian"}, {"not-russian", "settingLanguage:not-russian"},
		{"without-words", "settingLanguage:without-words"}},
}

// waveSeed is the seed of this setting's value, "" for Any or a value the setting doesn't have.
func waveSeed(key, v string) string {
	for _, p := range waveValues[key] {
		if p[0] == v {
			return p[1]
		}
	}
	return ""
}

func (d *daemon) waveFile() string { return filepath.Join(d.dir, "wave") }

// readWaveSettings reads dir/wave: a "key=value" line a setting. A missing file or line, or a value
// the setting doesn't have, is Any, so a file written by hand never sends Yandex a made-up seed.
func readWaveSettings(dir string) waveSettings {
	s := waveSettings{}
	b, _ := os.ReadFile(filepath.Join(dir, "wave"))
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if ok && waveSeed(k, v) != "" {
			s[k] = v
		}
	}
	return s
}

// writeWaveSettings saves s to dir/wave, leaving out what is Any.
func writeWaveSettings(dir string, s waveSettings) error {
	var b strings.Builder
	for _, k := range waveKeys {
		if waveSeed(k, s[k]) != "" {
			b.WriteString(k + "=" + s[k] + "\n")
		}
	}
	return q2.WriteFile(filepath.Join(dir, "wave"), []byte(b.String()))
}

// seeds are a new My Wave session's seeds: the occasion's, or the user's own wave without one,
// then one for each other setting that isn't Any.
func (s waveSettings) seeds() []string {
	first := waveSeed("occasion", s["occasion"])
	if first == "" {
		first = "user:onyourwave"
	}
	out := []string{first}
	for _, k := range waveKeys[1:] {
		if seed := waveSeed(k, s[k]); seed != "" {
			out = append(out, seed)
		}
	}
	return out
}

// nextWaveValue is the value after v as a press cycles the setting: its values in order, then Any.
func nextWaveValue(key, v string) string {
	vs := waveValues[key]
	for i, p := range vs {
		if p[0] == v {
			if i+1 < len(vs) {
				return vs[i+1][0]
			}
			return ""
		}
	}
	if len(vs) == 0 {
		return ""
	}
	return vs[0][0]
}

// summary names the settings that aren't Any, in the page's order: "Calm · Wordless", "" for none.
func (s waveSettings) summary(l lang) string {
	var names []string
	for _, k := range waveKeys {
		if waveSeed(k, s[k]) != "" {
			names = append(names, l.t("wave_"+k+"_"+s[k]))
		}
	}
	return strings.Join(names, " · ")
}

// waveSettingRow is a setting's row on the My Wave Settings page, "Mood: Calm": a press moves it on.
func waveSettingRow(l lang, key, v string) q2spot.Row {
	name := l.t("wave_" + key + "_any")
	if waveSeed(key, v) != "" {
		name = l.t("wave_" + key + "_" + v)
	}
	return q2spot.Row{Kind: "action", URI: "waveset", Title: l.t("wave_"+key) + ": " + name, Context: key}
}

// waveSettingsPage is My Wave Settings: Play My Wave, which starts a wave with them, then a row a
// setting. Choosing settings needs no sign-in: they are kept on the card.
func (d *daemon) waveSettingsPage(l lang) q2spot.Reply {
	s := readWaveSettings(d.dir)
	rows := []q2spot.Row{{Kind: "action", URI: "wave", Title: l.t("play_wave")}}
	for _, k := range waveKeys {
		rows = append(rows, waveSettingRow(l, k, s[k]))
	}
	return q2spot.Reply{Rows: rows}
}

// waveSet moves a setting to its next value and saves it. A wave that plays keeps its own settings;
// the next one started uses these. The message is empty, so the page shows the new value at once.
func (d *daemon) waveSet(l lang, key string) q2spot.Reply {
	if _, ok := waveValues[key]; !ok {
		return q2spot.Fail(q2spot.Unsupported, l.t("unsupported"))
	}
	s := readWaveSettings(d.dir)
	s[key] = nextWaveValue(key, s[key])
	if err := writeWaveSettings(d.dir, s); err != nil {
		log.Printf("saving the My Wave settings: %v", err)
		return q2spot.Fail(q2spot.Error, l.t("wave_save_error"))
	}
	return q2spot.Reply{}
}
