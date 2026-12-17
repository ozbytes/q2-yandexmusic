# Yandex Music for the Shanling Q2

**English** | [Русский](README.ru.md)

A Yandex Music app for the Shanling Q2 running the [Q2 Pod](https://github.com/DiamondBond/q2-pod)
firmware. It runs from the memory card as a Q2 Pod card app and shows up in **Streaming**.

This README is kept in English and Russian. When you change one, change the other to match.

**Status:** you can sign in, play My Wave and your own music (liked songs, playlists, albums,
artists, the chart), search Yandex Music, like or dislike the song playing, see a song's lyrics in
Now Playing, save songs, albums and playlists to the card to play without Wi-Fi, and download
audiobooks to listen to from the Q2's own Library.

**Where it works:** with a Yandex Plus subscription, anywhere. Without Plus, Yandex Music only plays
in the countries it serves: elsewhere the Q2's connection has to go through one of them, for example
with a VPN on your home router, or the menu says Yandex Music isn't available here.

## Install

1. Download `q2-yandexmusic-*.zip` from the
   [latest release](https://github.com/ozbytes/q2-yandexmusic/releases/latest).
2. With the Q2 powered off, unzip it at the root of the memory card, so the card has a
   `.yandexmusic` folder.
3. Turn the Q2 on and open **Streaming → Yandex Music**.

## Sign in

1. Open **Streaming → Yandex Music** on the Q2 and press **Sign In from Your Phone**. The Q2 shows a
   QR code, the address `ya.ru/device` and, under **PIN**, the code to enter.
2. Scan the QR code with your phone, or open the address, and sign in to your Yandex ID.
3. Enter the code shown under **PIN** on the Q2. Within a few seconds the Q2 says *Signed in*; go back to the
   menu, which now shows your name.

The code renews itself every few minutes, so use the one on screen. The sign-in lasts about a year
and is kept on the card in `.yandexmusic/token`: treat that file like a password. **Sign Out** in
the menu, or deleting the file, signs the Q2 out.

The app starts in Russian when the Q2 itself is set to Russian (**System settings → Language**,
with a language pack installed from the App Store), and in English otherwise. **Language** in the
menu switches the app between English and Russian, and the app keeps that choice from then on.
Words the Q2 draws itself, such as *Loading…* and *Retry*, follow the Q2's own language.

## My Wave

Press **My Wave** at the top of the menu. A few seconds later the first song plays in Now Playing,
with its title, artist and cover, and the next songs follow on their own, for as long as you
listen. Next and Previous work as usual.

As on your phone, My Wave learns from what you do: the app tells Yandex when you skip a song or
listen to the end. Songs are fetched just ahead of the one playing and deleted after you've moved
on, so they don't fill the card or appear in the Q2's Library. Pressing My Wave again starts a
fresh wave.

**My Wave Settings**, under My Wave in the menu, shapes the wave as on your phone. Each row changes
when you press it: **Occasion** (Dancing, Waking up, Traveling, Working, Working out, Relaxing,
Falling asleep) starts a wave made for it in place of yours; **Character** (Favorite, Unfamiliar,
Popular), **Mood** (Energetic, Cheerful, Calm, Sad) and **Language** (Russian, Foreign, Wordless)
narrow down any wave. **Any** leaves a setting out. The settings are kept on the card and used every
time My Wave starts, and the My Wave row names the ones in use. A wave already playing keeps its
settings: press **Play My Wave** at the top of the page to start one with the new ones.

**Lyrics:** songs come with their lyrics when Yandex has them, and Now Playing shows them. Most are
timed, so they scroll with the song and light the line being sung; others show as plain text.
Songs saved to the card keep their lyrics, so they show without Wi-Fi too. Songs saved with a
version before q2-v0.9 have none: delete one and save it again to get them.

**Stop Yandex Music** and **Sign Out** pause playback and delete every streamed song from the card.
(Pausing needs Q2 Pod 1.6.0 or later, and it pauses whatever is playing.) Songs saved to the card
for good are never touched.

**Quality** in the menu chooses how songs are fetched:

- **Lossless (FLAC)**: the best, and the default with Yandex Plus. Songs arrive as real FLAC, about
  30 MB each, so they take longer to fetch than MP3. A song Yandex has no lossless version of, and
  every song without Plus, comes as MP3 at 320 kbps.
- **High (MP3 320)**: about 8 MB a song, the default without Plus, and quicker to start on a slow
  connection.
- **Normal**: smaller files still.

The app keeps three songs ready ahead and fetches two at a time, so Next usually plays at once.
Right after starting, or after several Nexts in a row, the next song may take a few seconds.

## Your music and search

The menu leads with **Search** (the magnifying glass in the title bar on newer Q2 Pod) and **My Wave**,
then **Liked Songs**, **Playlists** (Yandex's personal ones such as Премьера, then yours and the ones
you liked), **Albums**, **Artists** and the **Chart**, then **Books** (see
[Audiobooks](#audiobooks)), **Downloads** and **Saved Songs** (see
[Save to the card](#save-to-the-card)). Your account, Quality, Language and Sign Out are under
**Settings**.

Every list of songs starts with **Play All**; pressing a song plays the list from that song. Songs
Yandex won't play show as "Not available" and are passed over.

The Q2's keyboard types Latin letters only, and that's enough: Yandex finds Russian names from them
(type `kino` to find **КИНО**). Results show the best match, then Songs, Artists, Albums and
Playlists.

On Q2 Pod versions that show covers in app lists, playlists, albums, artists and songs show their
covers. A list opened for the first time can take a second or two longer while its covers arrive.

While a song from the app plays, its hold menu's **Go to Album** opens that album in the app, and
**Go to Artist** opens the artist's page. Where Q2 Pod supports tabs, that artist page has two,
**Top Songs** and **Albums**: swipe sideways on the screen to change tabs.

## Save to the card

Songs you save are kept on the card for good and play without Wi-Fi.

**How to save.** In any list of songs, hold **Play/Pause** on a song to save it. Hold it on an album
or a playlist in a list to save the whole album or playlist. Inside a list of songs, the **Download All**
row, just under **Play All**, saves every song in the list. A message says *Saving to the card* (or
how many songs), or, when there was nothing new, *Already in the queue* or *Already saved*. A song
already saved is marked **On the card** and isn't downloaded again; songs Yandex won't play are
passed over.

Songs are saved at the **Quality** you chose, so lossless songs are large: roughly 30 MB each.
They go in the card's `Yandex Music` folder, as `Yandex Music/<artist>/<year> - <album>/`, with their tags, so they
also appear in the Q2's own Library. Songs saved with no album go straight into the artist's folder.
The Library updates by itself once playback stops (on Q2 Pod versions that let an app ask for
that); the Downloads page says *The Library updates when playback stops* while it waits. On older
versions it says *Run Update Library to see new songs*: run **Update Library** yourself.

**Downloads** (in the menu, with the number of songs left beside it) shows the queue. Songs are
saved one at a time. You see the song being saved with a moving bar and its percentage, then
**Retry Failed** and **Clear Queue**, then the waiting songs, then any that failed, each with its
reason (for example *Failed three times* or *Can't be saved to the card*). A long queue shows its
first 40 waiting songs and how many more wait, and as many failed songs as there is room for, with
how many more failed. While the queue has work the page keeps itself up to date.

- **Retry Failed** tries all the failed songs again.
- **Clear Queue** empties the queue and stops the song being saved. Songs already saved stay.
- Press a waiting song to remove it from the queue.
- Press a failed song to try it again.

The queue never gives up on a song for trouble that isn't the song's: it waits, says why at the top
of the page, and carries on by itself. It waits when there is no Wi-Fi (*Can't reach Yandex Music*),
when the sign-in has expired, when the card is in use, for example by USB storage (*The card is in
use*), when the card is nearly full (*The card is full*) and when Yandex is busy. It also waits
while the app is fetching a song to play, so My Wave doesn't stutter. It keeps its place when you
restart the Q2 or the app, and carries on the next time the app runs.

**Saved Songs** lists your saved songs by artist, then album. Press a song to play it, or an album
to play it from the card in track order: this works with Wi-Fi off.

**Deleting saved songs.** Saved Songs starts with **Select to Delete**. It opens your artists,
albums and songs again, with a tick on each song: press a song to tick it. Each artist's and
album's page starts with **Select All**, which ticks all of it. Once something is ticked, the page
starts with **Delete Selected** and how many songs it holds; it opens a page that says what will
go. Press **Delete** there, or Return to cancel. The songs are removed from the card with the album
and artist folders they leave empty, they no longer say "On the card", and saved playlists that
listed them lose those songs. The Q2's Library is updated the same way as after saving. Ticks you
leave untouched for ten minutes are forgotten, and there is no undo: to get a song back, save it
again.

**Playlists.** Saving a playlist, or Liked Songs, also makes a playlist on the Q2 with its songs in
Yandex's order, once none of its songs is still waiting to be saved. Songs that failed are left
out. Liked Songs becomes *Yandex Liked Songs*. A playlist of your own on the Q2 with the same name
is never replaced: the app's is added as `<name> (Yandex)`. Playlists show up in the Q2's Playlists when the Library updates. If the Downloads page says
*Saved playlists: run Import Playlists*, run **Import Playlists** on the Q2 once: this happens when
Q2 Pod can't be asked, or when a playlist of that name may already be the app's.

While a saved song plays, the app's menu shows **Now Playing**, which opens **This Song** for it as
for a My Wave song: **Like** and **Dislike** go to Yandex. **Dislike** doesn't skip a saved song,
as it isn't in My Wave's queue. This needs a Q2 Pod version that tells apps which song is playing.
⋯ in Now Playing opens This Song only for songs the app started itself, such as My Wave, so for a
saved song use the app's menu.

**Sign Out** empties the queue but keeps the songs already saved.

## Audiobooks

**Books** is in the menu, after the Chart. It lists the audiobooks you have liked in Yandex Music,
with their covers and narrators, and says how many of a book's chapters are on the card. **Search
Books** at its top finds more: type a title, and a **Found:** row with what you typed appears on
the Books page; press it to see the results. Search Books needs a recent Q2 Pod; on an older one
the row says a newer Q2 Pod is needed. Press a book to see its chapters.

Books are saved to the card, never streamed. Hold **Play/Pause** on a book, or press
**Download Book** on its page, to save every chapter that isn't saved yet; a message counts the
chapters. Press a single chapter on the book's page, or hold **Play/Pause** on it, to save just that
one. The chapters join the queue on the **Downloads** page, behind whatever was queued before them,
and are saved by the same rules as songs.
A book is checked against the room on the card first: if there isn't enough, nothing is queued and
the message says how much is needed.

Chapters are MP3, at about 192 kbps whatever **Quality** says, so a long book is over a gigabyte.
They go in the card's `Audiobooks` folder, one folder for each book, as
`Audiobooks/<title> (<narrator>)/001 - <chapter> [id].mp3`, in order. Two readings of one book each
get their own folder.

**Listening.** Open the Q2's own **Library**, then **Audiobooks**: the Q2 keeps your place in each
book and the speed you chose for it, so you can stop mid-chapter, play music and come back to where
you were. New chapters show there without **Update Library**. On a book's page in the app, saved
chapters say **On the card**; press one to play the book from that chapter, in order. The app keeps
no listening place of its own, and your places are not shared with the Yandex Music app on your
phone: each device remembers its own.

**Saved Books** lists the books on the card, and works with Wi-Fi off, signed in or not. It shows
only while a book is on the card. On the Books page it comes after Search Books (and the Found
row). In the app's first menu it shows only when the app is offline, signed out, the sign-in has
expired, or Yandex Music isn't available where you are; signed in with Wi-Fi, reach it through
Books. Press a book in Saved Books to open its chapters, and press a chapter to play the book from
there.

**Deleting a saved book.** While a book is on the card, Saved Books starts with a
**Select to Delete** row, and the Select to Delete page in Saved Songs has a **Books** row that
opens the same list of books. Press a book to tick it, then **Delete Selected** and **Delete**, as
for songs. The book's folder goes with its chapters. Books and songs can be ticked together, and
there is no undo: to get a book back, save it again.

The app only manages what it saved itself: books you copied into `Audiobooks` from a computer never
appear in Saved Books and are never changed or deleted.

## Like and dislike

While a My Wave song plays, press **⋯** in Now Playing (Q2 Pod 1.8.1 or later) to open **This Song**,
or choose **Now Playing** in the app's menu. It shows the song and:

- **Like**, which adds it to your liked songs on Yandex. It then reads **Liked ✓**; press it again
  to remove the like.
- **Dislike**, which tells Yandex and My Wave you don't want it and skips to the next song at once.
  Songs before it are no longer in the queue, so Previous can't go back past it.
- **Save to the Card**, which saves the song playing to the card (see
  [Save to the card](#save-to-the-card)). Once it is saved, the row reads **On the card**.

My Wave learns from both, as on your phone.

## Build

You need Go 1.27 or later and Python 3.

```sh
contrib/shanlingq2/build.sh
```

This writes the zip to `target/shanlingq2/`. On Windows, run it from Git Bash as
`PYTHON=py contrib/shanlingq2/build.sh`.

Tests: `go test ./...`, and `python3 contrib/shanlingq2/test_launcher.py` on Linux or macOS.
[contrib/shanlingq2/README](contrib/shanlingq2/README) explains the card files and how the app
runs on the Q2.

## Release

1. Change `version` in [cmd/q2-yandexmusic/main.go](cmd/q2-yandexmusic/main.go), for example
   to `q2-v0.2`.
2. Add a section for that version at the top of [CHANGELOG.md](CHANGELOG.md): what changed, in
   plain words, in English and Russian.
3. Commit it and push a tag with the same name: `git tag q2-v0.2 && git push origin q2-v0.2`.

The release workflow tests, builds and attaches the zip to the release, and puts the version's
changelog section and the install steps on the release page.

## Credits

This app is built on the work of these projects. Thank you to their authors.

- [yandex-music-api](https://github.com/MarshalX/yandex-music-api) by
  [MarshalX](https://github.com/MarshalX) (LGPL-3.0): the Python library for Yandex Music's API,
  which Yandex doesn't document. How the app signs in, what it asks Yandex for and how it signs its
  requests all follow this library. The app doesn't include its code: it does the same in Go.
- [q2-deezer](https://github.com/group-a-study/q2-deezer) (AGPL-3.0): the Deezer app for Q2 Pod
  that this app is modelled on. Its protocol, launcher and packaging code, and its helpers for
  logging, song tags, QR codes, secure connections and the card, come from it.
- [OpenDeezer](https://github.com/Cycl0o0/OpenDeezer) (AGPL-3.0): where q2-deezer's logger came
  from.
- [Q2 Pod](https://github.com/DiamondBond/q2-pod): the Shanling Q2 firmware the app runs on, with
  its card apps, its App Store and the documentation of how apps talk to it.
- [QR Code generator](https://github.com/nayuki/QR-Code-generator) by Project Nayuki
  (MIT): the sign-in QR code follows its design.
- Go libraries kept in `vendor/`: [id3v2](https://github.com/bogem/id3v2) (MIT) for MP3 tags;
  [go-flac](https://github.com/go-flac/go-flac), [flacvorbis](https://github.com/go-flac/flacvorbis)
  and [flacpicture](https://github.com/go-flac/flacpicture) (Apache-2.0) for FLAC tags and covers;
  [golang.org/x/text](https://github.com/golang/text) (BSD-3-Clause), which id3v2 uses for
  text encodings.
- Mozilla's root certificates, as [curl packages them](https://curl.se/docs/caextract.html)
  (MPL-2.0), in `internal/tlsroots/cacert.pem`, for secure connections.

## License

[AGPL-3.0](LICENSE). The libraries in `vendor/` and the certificate list keep their own licenses,
listed above.
