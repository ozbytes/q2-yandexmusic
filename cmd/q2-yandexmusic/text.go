package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ozbytes/q2-yandexmusic/internal/q2"
)

// lang is the language of the app's own text: rows, messages and the sign-in note. Text Q2 Pod
// draws itself (Loading…, Retry, More…) is in the Q2's language, which a language pack sets.
type lang int

const (
	langEN lang = iota // the default, matching the firmware
	langRU
)

// texts holds every phrase the app shows, in English and Russian, by a short key.
var texts = map[string][2]string{
	"stop":        {"Stop Yandex Music", "Остановить Яндекс Музыку"},
	"stopped":     {"Yandex Music stopped", "Яндекс Музыка остановлена"},
	"unsupported": {"Not supported yet", "Пока не поддерживается"},
	// The note on Q2 Pod's QR page while signing in, under the code on its PIN line. Q2 Pod shows a
	// note only beside a code, and its own words otherwise ("No code yet", "Connect the Q2 to Wi-Fi").
	"code_note": {"Enter the PIN on that page", "Введите PIN на этой странице"},
	"signed_in": {"Signed in. Go back to the menu", "Вход выполнен. Вернитесь в меню"},

	// The menu.
	"signin_phone":  {"Sign In from Your Phone", "Войти с телефона"},
	"signin_sub":    {"Press to show the code", "Нажмите, чтобы показать код"},
	"signing_in":    {"Signing in…", "Входим…"},
	"expired":       {"Your sign-in has expired", "Срок входа истёк"},
	"signin_again":  {"Sign In Again", "Войти снова"},
	"offline":       {"Can't reach Yandex Music", "Нет связи с Яндекс Музыкой"},
	"offline_sub":   {"Check the Q2's Wi-Fi", "Проверьте Wi-Fi на Q2"},
	"region":        {"Yandex Music isn't available here", "Яндекс Музыка здесь недоступна"},
	"region_sub":    {"It needs Yandex Plus, or a supported country", "Нужен Яндекс Плюс или поддерживаемая страна"},
	"plus":          {"Plus", "Плюс"},
	"no_plus":       {"No Plus subscription", "Нет подписки Плюс"},
	"signout":       {"Sign Out", "Выйти"},
	"signed_out":    {"Signed out", "Вы вышли из аккаунта"},
	"signout_error": {"Couldn't sign out", "Не удалось выйти"},
	"language":      {"Language: English", "Язык: русский"},
	"lang_error":    {"Couldn't save the language", "Не удалось сохранить язык"},

	// My Wave.
	"wave":    {"My Wave", "Моя волна"},
	"playing": {"Playing", "Играет"},
	// My Wave Settings: Yandex's own names for its wave settings, in each language.
	"wave_settings":                 {"My Wave Settings", "Настройки Моей волны"},
	"play_wave":                     {"Play My Wave", "Включить Мою волну"},
	"wave_save_error":               {"Couldn't save the setting", "Не удалось сохранить настройку"},
	"wave_occasion":                 {"Occasion", "Занятие"},
	"wave_occasion_any":             {"Any", "Любое"},
	"wave_occasion_dance":           {"Dancing", "Танцую"},
	"wave_occasion_wake-up":         {"Waking up", "Просыпаюсь"},
	"wave_occasion_road-trip":       {"Traveling", "В дороге"},
	"wave_occasion_work-background": {"Working", "Работаю"},
	"wave_occasion_workout":         {"Working out", "Тренируюсь"},
	"wave_occasion_relaxed":         {"Relaxing", "Отдыхаю"},
	"wave_occasion_fall-asleep":     {"Falling asleep", "Засыпаю"},
	"wave_character":                {"Character", "Характер"},
	"wave_character_any":            {"Any", "Любой"},
	"wave_character_favorite":       {"Favorite", "Любимое"},
	"wave_character_discover":       {"Unfamiliar", "Незнакомое"},
	"wave_character_popular":        {"Popular", "Популярное"},
	"wave_mood":                     {"Mood", "Настроение"},
	"wave_mood_any":                 {"Any", "Любое"},
	"wave_mood_active":              {"Energetic", "Бодрое"},
	"wave_mood_fun":                 {"Cheerful", "Весёлое"},
	"wave_mood_calm":                {"Calm", "Спокойное"},
	"wave_mood_sad":                 {"Sad", "Грустное"},
	"wave_language":                 {"Language", "Язык"},
	"wave_language_any":             {"Any", "Любой"},
	"wave_language_russian":         {"Russian", "Русский"},
	"wave_language_not-russian":     {"Foreign", "Иностранный"},
	"wave_language_without-words":   {"Wordless", "Без слов"},
	"wave_starting":                 {"Starting My Wave…", "Запускаем Мою волну…"},
	"signin_first":                  {"Sign in first", "Сначала войдите в аккаунт"},

	// The This Song page.
	"now_playing":     {"Now Playing", "Сейчас играет"},
	"nothing_playing": {"Nothing from Yandex Music is playing", "Из Яндекс Музыки ничего не играет"},
	"like":            {"Like", "Нравится"},
	"liked":           {"Liked ✓", "Нравится ✓"},
	"press_remove":    {"Press to remove", "Нажмите, чтобы убрать"},
	"dislike":         {"Dislike", "Не нравится"},
	"dislike_sub":     {"Skip it and don't play it again", "Пропустить и больше не ставить"},
	"liked_msg":       {"Liked", "Добавлено в «Мне нравится»"},
	"unliked_msg":     {"Removed from your likes", "Убрано из «Мне нравится»"},
	"disliked_msg":    {"Disliked: skipping", "Не нравится: пропускаем"},
	"disliked_only":   {"Disliked", "Не нравится"},
	"song_gone":       {"That song isn't playing any more", "Эта песня уже не играет"},
	"yandex_error":    {"Yandex Music refused that", "Яндекс Музыка не приняла запрос"},

	// Lists.
	"loading":         {"Loading…", "Загрузка…"},
	"search_hint":     {"Search Yandex Music", "Поиск в Яндекс Музыке"},
	"still_loading":   {"Still loading. Try again in a moment", "Ещё загружается. Попробуйте через минуту"},
	"liked_songs":     {"Liked Songs", "Мне нравится"},
	"playlists":       {"Playlists", "Плейлисты"},
	"albums":          {"Albums", "Альбомы"},
	"artists":         {"Artists", "Исполнители"},
	"chart":           {"Chart", "Чарт"},
	"settings":        {"Settings", "Настройки"},
	"play_all":        {"Play All", "Слушать всё"},
	"not_available":   {"Not available", "Недоступно"},
	"n_songs_one":     {"%d song", "%d песня"},  // 1, 21, 101…
	"n_songs_few":     {"%d songs", "%d песни"}, // 2–4, 22–24… (Russian only)
	"n_songs_many":    {"%d songs", "%d песен"}, // 0, 5–20, 25–30…
	"goto_unknown":    {"This isn't a Yandex Music song", "Это не песня из Яндекс Музыки"},
	"goto_no_album":   {"This song has no album", "У этой песни нет альбома"},
	"goto_no_artist":  {"This song has no artist", "У этой песни нет исполнителя"},
	"top_songs":       {"Top Songs", "Популярные"},
	"nothing_here":    {"Nothing here yet", "Здесь пока пусто"},
	"nothing_found":   {"Nothing found", "Ничего не найдено"},
	"found_songs":     {"Songs (%d)", "Песни (%d)"},
	"found_artists":   {"Artists (%d)", "Исполнители (%d)"},
	"found_albums":    {"Albums (%d)", "Альбомы (%d)"},
	"found_playlists": {"Playlists (%d)", "Плейлисты (%d)"},

	// Saving to the card: the toasts, why the queue waits, and why a song failed.
	"saving_one":     {"Saving to the card", "Сохраняем на карту"},
	"saving_n":       {"Saving %d songs", "Сохраняем песен: %d"},
	"already_saved":  {"Already saved", "Уже сохранено"},
	"already_queued": {"Already in the queue", "Уже в очереди"},
	"yandex_liked":   {"Yandex Liked Songs", "Yandex Liked Songs"}, // a playlist file's name, the same in both
	"untitled":       {"Yandex Playlist", "Yandex Playlist"},       // the name of a playlist with no title
	"card_full":      {"The card is full", "Карта заполнена"},
	"card_away":      {"The card is in use", "Карта занята"},
	"card_error":     {"Couldn't write to the card", "Не удалось записать на карту"},
	"yandex_busy":    {"Yandex Music is busy. Trying again soon", "Яндекс Музыка перегружена. Попробуем ещё раз"},
	"fail_crash":     {"Failed three times", "Не удалось три раза"},
	"fail_name":      {"Can't be saved to the card", "Нельзя сохранить на карту"},
	"fail_other":     {"Couldn't save it", "Не удалось сохранить"},
	"unqueued":       {"Removed from the queue", "Убрано из очереди"},
	"not_queued":     {"That song isn't in the queue", "Этой песни нет в очереди"},
	"nothing_failed": {"No failed songs", "Нет песен с ошибкой"},
	"queue_cleared":  {"Queue cleared", "Очередь очищена"},

	// The Downloads and Saved Songs pages, and Download All.
	"download_all":    {"Download All", "Скачать всё"},
	"downloads":       {"Downloads", "Загрузки"},
	"saved_songs":     {"Saved Songs", "Сохранённые песни"},
	"save_song":       {"Save to the Card", "Сохранить на карту"},
	"on_card":         {"On the card", "На карте"},
	"queue_empty":     {"Nothing in the queue", "Очередь пуста"},
	"hold_to_save":    {"Hold Play/Pause on a song to save it", "Удерживайте Play/Pause на песне, чтобы сохранить"},
	"retry_failed":    {"Retry Failed", "Повторить неудачные"},
	"clear_queue":     {"Clear Queue", "Очистить очередь"},
	"more_waiting":    {"%d more in the queue", "Ещё в очереди: %d"},
	"more_failed":     {"%d more failed", "Ещё с ошибкой: %d"},
	"select_delete":   {"Select to Delete", "Выбрать для удаления"},
	"delete_selected": {"Delete Selected (%s)", "Удалить выбранное (%s)"},
	"select_all":      {"Select All", "Выбрать всё"},
	"clear_all":       {"Clear All", "Снять всё"},
	"clear_selection": {"Clear Selection", "Снять выбор"},
	"picked":          {"Selected", "Выбрано"},
	"delete_ask":      {"Delete %s from the card?", "Удалить с карты: %s?"},
	"delete_now":      {"Delete", "Удалить"},
	"delete_back":     {"Press Return to cancel", "Нажмите Return для отмены"},
	"deleting_n":      {"Deleting %s", "Удаляем: %s"},
	"nothing_picked":  {"Nothing is selected", "Ничего не выбрано"},
	"saved_empty":     {"No saved songs yet", "Сохранённых песен пока нет"},

	// The Books pages: the user's audiobooks, a search for more, a book's chapters and the books saved.
	"books":             {"Books", "Книги"},
	"search_books":      {"Search Books", "Поиск книг"},
	"saved_books":       {"Saved Books", "Сохранённые книги"},
	"books_found":       {"Found: %s", "Найдено: %s"},
	"download_book":     {"Download Book", "Скачать книгу"},
	"n_chapters_one":    {"%d chapter", "%d глава"},       // 1, 21, 101…
	"n_chapters_few":    {"%d chapters", "%d главы"},      // 2–4, 22–24… (Russian only)
	"n_chapters_many":   {"%d chapters", "%d глав"},       // 0, 5–20, 25–30…
	"book_size":         {"%s, about %s", "%s, около %s"}, // the chapter count, then a size
	"n_of_on_card":      {"%d of %d on the card", "%d из %d на карте"},
	"saving_chapters":   {"Saving %s", "Сохраняем: %s"},
	"no_room":           {"Not enough room: about %s needed", "Мало места: нужно около %s"},
	"in_queue":          {"In the queue", "В очереди"},
	"saved_books_empty": {"No saved books yet", "Сохранённых книг пока нет"},
	"needs_firmware":    {"Search Books needs a newer Q2 Pod", "Для поиска книг нужна новая Q2 Pod"},
	"n_min":             {"%d min", "%d мин"}, // a chapter's length
	"size_mb":           {"%d MB", "%d МБ"},
	"size_gb":           {"%s GB", "%s ГБ"}, // one decimal: "1.5 GB", "1,5 ГБ"

	// The Library, on the Downloads page.
	"library_later":   {"The Library updates when playback stops", "Медиатека обновится, когда музыка остановится"},
	"library_by_hand": {"Run Update Library to see new songs", "Запустите Update Library, чтобы увидеть новые песни"},
	"library_import":  {"Saved playlists: run Import Playlists", "Сохранённые плейлисты: запустите Import Playlists"},
	"library_failed":  {"The Library couldn't be updated", "Не удалось обновить медиатеку"},

	// Quality, as its menu row reads.
	"quality_lossless": {"Quality: Lossless (FLAC)", "Качество: без потерь (FLAC)"},
	"quality_high":     {"Quality: High (MP3 320)", "Качество: высокое (MP3 320)"},
	"quality_normal":   {"Quality: Normal", "Качество: обычное"},
	"quality_error":    {"Couldn't save the quality", "Не удалось сохранить качество"},
}

// t is the phrase for key in l. An unknown key is a mistake in the code: tests fail on it, and
// the app shows the key itself rather than nothing.
func (l lang) t(key string) string {
	pair, ok := texts[key]
	if !ok {
		if testing.Testing() {
			panic("no text for " + key)
		}
		return key
	}
	return pair[l]
}

// code is the language's code, as the setting file and Yandex's Accept-Language take it.
func (l lang) code() string {
	if l == langRU {
		return "ru"
	}
	return "en"
}

// q2Data is the Q2's own settings folder, where Q2 Pod keeps config.ini; tests point it elsewhere.
var q2Data = "/mnt/data"

// readLang is the language chosen on the app's Language row, saved in dir/language. Until one is
// chosen it is the Q2's own: Russian while the Q2 is set to Russian, English otherwise.
func readLang(dir string) lang {
	b, _ := os.ReadFile(filepath.Join(dir, "language"))
	switch strings.TrimSpace(string(b)) {
	case "ru":
		return langRU
	case "en":
		return langEN
	}
	if code := q2Lang(); code == "ru" || strings.HasPrefix(code, "ru_") {
		return langRU
	}
	return langEN
}

// q2Lang is the code of the language the Q2 itself is in, in lower case, or "" for English. Q2 Pod
// (1.9.1 and later) saves the code picked on System settings' Language row as LANG under [Q2POD]
// in config.ini, and copies that language pack's table to q2-lang-<code>.tsv beside it. Q2 Pod
// counts the language only while that copy is there (removing the pack goes back to English), so
// this checks for it too. An app may read /mnt/data but not write it.
func q2Lang() string {
	b, err := os.ReadFile(filepath.Join(q2Data, "config.ini"))
	if err != nil {
		return ""
	}
	section, code := "", ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
		} else if k, v, ok := strings.Cut(line, "="); ok && section == "Q2POD" && strings.TrimSpace(k) == "LANG" {
			code = strings.TrimSpace(v)
		}
	}
	if !isLangCode(code) {
		return ""
	}
	if _, err := os.Stat(filepath.Join(q2Data, "q2-lang-"+code+".tsv")); err != nil {
		return ""
	}
	return strings.ToLower(code)
}

// isLangCode is whether s is a language code as Q2 Pod takes one: 2 to 11 letters and underscores.
func isLangCode(s string) bool {
	if len(s) < 2 || len(s) > 11 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_') {
			return false
		}
	}
	return true
}

// writeLang saves l as dir/language.
func writeLang(dir string, l lang) error {
	return q2.WriteFile(filepath.Join(dir, "language"), []byte(l.code()+"\n"))
}
