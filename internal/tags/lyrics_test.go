package tags

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/bogem/id3v2/v2"
	"github.com/go-flac/flacvorbis"
	flac "github.com/go-flac/go-flac"
)

const words = "[00:01.00] Строка"

// mp3Lyrics writes an MP3 tagged with lyrics and returns its USLT frames.
func mp3Lyrics(t *testing.T, lyrics string) []id3v2.UnsynchronisedLyricsFrame {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.mp3.part")
	os.WriteFile(path, make([]byte, 2000), 0o644)
	in := info
	in.Lyrics = lyrics
	if err := Write(path, in); err != nil {
		t.Fatal(err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tag.Close()
	var out []id3v2.UnsynchronisedLyricsFrame
	for _, f := range tag.GetFrames(tag.CommonID("Unsynchronised lyrics/text transcription")) {
		out = append(out, f.(id3v2.UnsynchronisedLyricsFrame))
	}
	return out
}

// flacLyrics writes a FLAC tagged with lyrics and returns its LYRICS comments.
func flacLyrics(t *testing.T, lyrics string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "b.flac.part")
	data, _ := minimalFLAC()
	os.WriteFile(path, data, 0o644)
	in := info
	in.Lyrics = lyrics
	if err := Write(path, in); err != nil {
		t.Fatal(err)
	}
	f, err := flac.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range f.Meta {
		if m.Type == flac.VorbisComment {
			c, _ := flacvorbis.ParseFromMetaDataBlock(*m)
			got, _ := c.Get("LYRICS")
			return got
		}
	}
	t.Fatal("no Vorbis comment")
	return nil
}

func TestLyricsMP3(t *testing.T) {
	fs := mp3Lyrics(t, words)
	if len(fs) != 1 || fs[0].Lyrics != words || fs[0].Language != "XXX" || fs[0].ContentDescriptor != "" {
		t.Fatalf("USLT %+v", fs)
	}
}

func TestLyricsFLAC(t *testing.T) {
	if got := flacLyrics(t, words); len(got) != 1 || got[0] != words {
		t.Fatalf("LYRICS %q", got)
	}
}

func TestNoLyricsNoFrame(t *testing.T) {
	if fs := mp3Lyrics(t, ""); len(fs) != 0 {
		t.Fatalf("USLT %+v", fs)
	}
	if got := flacLyrics(t, ""); len(got) != 0 {
		t.Fatalf("LYRICS %q", got)
	}
}

// The tag a streamed MP3 is written with, ahead of its audio, carries the lyrics too.
func TestLyricsID3Bytes(t *testing.T) {
	in := info
	in.Lyrics = words
	b, err := ID3(in)
	if err != nil {
		t.Fatal(err)
	}
	tag, err := id3v2.ParseReader(bytes.NewReader(b), id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	fs := tag.GetFrames(tag.CommonID("Unsynchronised lyrics/text transcription"))
	if len(fs) != 1 || fs[0].(id3v2.UnsynchronisedLyricsFrame).Lyrics != words {
		t.Fatalf("USLT %+v", fs)
	}
}

// The comments a lossless song is written with as it converts carry the lyrics too.
func TestLyricsFLACBlocks(t *testing.T) {
	in := info
	in.Lyrics = words
	b, err := FLACBlocks(in)
	if err != nil {
		t.Fatal(err)
	}
	// The first block is the Vorbis comment: a 4-byte header, then its data.
	c, err := flacvorbis.ParseFromMetaDataBlock(flac.MetaDataBlock{Type: flac.VorbisComment, Data: b[4 : 4+int(b[1])<<16|int(b[2])<<8|int(b[3])]})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Get("LYRICS"); len(got) != 1 || got[0] != words {
		t.Fatalf("LYRICS %q", got)
	}
}
