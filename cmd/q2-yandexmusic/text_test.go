package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Every phrase the app shows exists in both languages and fits a Q2SPOT/1 message.
func TestEveryTextHasBothLanguages(t *testing.T) {
	for key, pair := range texts {
		for i, s := range pair {
			if s == "" {
				t.Errorf("%s: language %d is empty", key, i)
			}
			if len(s) > 120 {
				t.Errorf("%s: language %d is %d bytes, over 120", key, i, len(s))
			}
		}
	}
}

// useQ2Data points the app at a temporary stand-in for the Q2's /mnt/data for one test.
func useQ2Data(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	q2Data = dir
	t.Cleanup(func() { q2Data = "/mnt/data" })
	return dir
}

// setQ2Lang saves code as the Q2's language, as Q2 Pod's Language page does: LANG under [Q2POD]
// in config.ini, with the pack's table copied beside it (tsv false leaves the copy out).
func setQ2Lang(t *testing.T, data, config, code string, tsv bool) {
	t.Helper()
	os.WriteFile(filepath.Join(data, "config.ini"), []byte(config), 0o644)
	if tsv {
		os.WriteFile(filepath.Join(data, "q2-lang-"+code+".tsv"), []byte("# Русский\n"), 0o644)
	}
}

func TestLangFile(t *testing.T) {
	useQ2Data(t)
	dir := t.TempDir()
	if readLang(dir) != langEN {
		t.Fatal("a missing file is not English")
	}
	os.WriteFile(filepath.Join(dir, "language"), []byte("ru\n"), 0o644)
	if readLang(dir) != langRU {
		t.Fatal(`"ru\n" is not Russian`)
	}
	os.WriteFile(filepath.Join(dir, "language"), []byte("de"), 0o644)
	if readLang(dir) != langEN {
		t.Fatal("an unknown language is not English")
	}
	if err := writeLang(dir, langRU); err != nil {
		t.Fatal(err)
	}
	if readLang(dir) != langRU {
		t.Fatal("written Russian not read back")
	}
}

// With no language chosen in the app, the app speaks Russian while the Q2 itself is in Russian.
func TestLangFollowsTheQ2(t *testing.T) {
	data := useQ2Data(t)
	dir := t.TempDir()
	cases := []struct {
		what, config, code string
		tsv                bool
		want               lang
	}{
		{"Russian", "[SYSSET]\nLANGUAGE=2\n[Q2POD]\nNAVHIDE=0\nLANG=ru\n", "ru", true, langRU},
		{"Russian with a region, CRLF and spaces", "[Q2POD]\r\n LANG = ru_RU \r\n", "ru_RU", true, langRU},
		{"Russian without its table (removed)", "[Q2POD]\nLANG=ru\n", "ru", false, langEN},
		{"another language", "[Q2POD]\nLANG=de\n", "de", true, langEN},
		{"English", "[Q2POD]\nLANG=\n", "", false, langEN},
		{"LANG in another section", "[OTHER]\nLANG=ru\n[Q2POD]\nNAVHIDE=0\n", "ru", true, langEN},
		{"not a code", "[Q2POD]\nLANG=../ru\n", "../ru", false, langEN},
	}
	for _, c := range cases {
		os.RemoveAll(data)
		os.MkdirAll(data, 0o755)
		setQ2Lang(t, data, c.config, c.code, c.tsv)
		if got := readLang(dir); got != c.want {
			t.Errorf("%s: language %d, want %d", c.what, got, c.want)
		}
	}
	os.RemoveAll(data)
	if readLang(dir) != langEN {
		t.Error("no config.ini is not English")
	}

	// A language chosen in the app wins over the Q2's, either way.
	os.MkdirAll(data, 0o755)
	setQ2Lang(t, data, "[Q2POD]\nLANG=ru\n", "ru", true)
	writeLang(dir, langEN)
	if readLang(dir) != langEN {
		t.Error("the app's English lost to the Q2's Russian")
	}
	setQ2Lang(t, data, "[Q2POD]\nLANG=\n", "", false)
	writeLang(dir, langRU)
	if readLang(dir) != langRU {
		t.Error("the app's Russian lost to the Q2's English")
	}
}

func TestTextLookup(t *testing.T) {
	if langEN.t("stop") != "Stop Yandex Music" || langRU.t("stop") != "Остановить Яндекс Музыку" {
		t.Fatalf("stop: %q / %q", langEN.t("stop"), langRU.t("stop"))
	}
	if langRU.code() != "ru" || langEN.code() != "en" {
		t.Fatal("codes")
	}
}
