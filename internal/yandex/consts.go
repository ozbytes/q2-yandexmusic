// Package yandex is a small client for Yandex Music's API, which Yandex doesn't document. What it
// sends follows the Python SDK at github.com/MarshalX/yandex-music-api. It knows nothing of the Q2.
package yandex

// Each value Yandex could change on its side is one constant here, so a change is a one-line fix.
const (
	APIBase   = "https://api.music.yandex.net"
	OAuthBase = "https://oauth.yandex.ru"

	// ClientID and ClientSecret are the official Android app's public OAuth credentials, which the
	// SDK uses for signing in on another device; Yandex lets no one register their own.
	ClientID     = "23cabbbdc6cd418abb4b39c32c41195d"
	ClientSecret = "53bc75238f0c4d08a118e51fe9203300"

	MusicClient = "YandexMusicAndroid/24023621" // the X-Yandex-Music-Client header
	UserAgent   = "Yandex-Music-API"

	// DesktopClient and FileInfoKey are the Windows desktop app's: get-file-info's signature is made
	// with the key and checked against that client header.
	DesktopClient = "YandexMusicDesktopAppWindows/5.95.0"
	FileInfoKey   = "kzqU4XhfCaY6B6JTHODeq5"

	// MP3Salt signs the older MP3 links from download-info.
	MP3Salt = "XGRlBW9FXlekgbPrRHuSiA"
)
