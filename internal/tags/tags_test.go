package tags

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/bogem/id3v2/v2"
	"github.com/go-flac/flacvorbis"
	flac "github.com/go-flac/go-flac"
)

var info = Info{Title: "Песня", Artist: "Артист", Album: "Альбом", Year: 2024, Track: 3, Cover: tinyJPEG()}

// tinyJPEG is a real 2×2 JPEG: the FLAC picture block decodes it for its size.
func tinyJPEG() []byte {
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil)
	return b.Bytes()
}

func TestTagMP3(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.mp3.part")
	audio := make([]byte, 2000)
	os.WriteFile(path, audio, 0o644)
	if err := Write(path, info); err != nil {
		t.Fatal(err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tag.Close()
	if tag.Title() != "Песня" || tag.Artist() != "Артист" || tag.Album() != "Альбом" || tag.Year() != "2024" {
		t.Fatalf("tags %q %q %q %q", tag.Title(), tag.Artist(), tag.Album(), tag.Year())
	}
	if tf := tag.GetTextFrame(tag.CommonID("Track number/Position in set")); tf.Text != "3" {
		t.Fatalf("track %q", tf.Text)
	}
	if len(tag.GetFrames(tag.CommonID("Attached picture"))) != 1 {
		t.Fatal("no picture")
	}
	b, _ := os.ReadFile(path)
	if !bytes.Equal(b[len(b)-2000:], audio) {
		t.Fatal("audio changed")
	}
}

// minimalFLAC is a FLAC stream with a STREAMINFO block and a frame's sync code: enough for tagging.
func minimalFLAC() ([]byte, []byte) {
	audio := append([]byte{0xFF, 0xF8}, bytes.Repeat([]byte{7}, 100)...)
	b := append([]byte("fLaC\x80\x00\x00\x22"), make([]byte, 34)...)
	return append(b, audio...), audio
}

func TestTagFLAC(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.flac.part")
	data, audio := minimalFLAC()
	os.WriteFile(path, data, 0o644)
	if err := Write(path, info); err != nil {
		t.Fatal(err)
	}
	f, err := flac.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cmts *flacvorbis.MetaDataBlockVorbisComment
	pics := 0
	for _, m := range f.Meta {
		switch m.Type {
		case flac.VorbisComment:
			cmts, _ = flacvorbis.ParseFromMetaDataBlock(*m)
		case flac.Picture:
			pics++
		}
	}
	if cmts == nil || pics != 1 {
		t.Fatalf("comments %v pictures %d", cmts, pics)
	}
	want := map[string]string{"TITLE": "Песня", "ARTIST": "Артист", "ALBUM": "Альбом", "TRACKNUMBER": "3", "DATE": "2024"}
	for k, v := range want {
		if got, _ := cmts.Get(k); len(got) != 1 || got[0] != v {
			t.Errorf("%s = %v", k, got)
		}
	}
	b, _ := os.ReadFile(path)
	if !bytes.Equal(b[len(b)-len(audio):], audio) {
		t.Fatal("audio changed")
	}
}

func TestTagFLACRefusesGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.flac.part")
	junk := make([]byte, 500)
	rand.Read(junk)
	os.WriteFile(path, junk, 0o644)
	if err := Write(path, info); err == nil {
		t.Fatal("garbage tagged")
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, junk) {
		t.Fatal("garbage changed")
	}
}

// A FLAC tagged as the app stops is left untouched, with no temporary file behind.
func TestTagFLACCancelled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "d.flac.part")
	data, _ := minimalFLAC()
	os.WriteFile(path, data, 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WriteContext(ctx, path, info); err == nil {
		t.Fatal("tagged although cancelled")
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, data) {
		t.Fatal("file changed")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tag-*")); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

// ID3 is a tag to write ahead of an MP3's audio, so a song is written in one pass.
func TestID3Bytes(t *testing.T) {
	b, err := ID3(info)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "e.mp3")
	os.WriteFile(path, append(b, make([]byte, 2000)...), 0o644)
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tag.Close()
	if tag.Title() != "Песня" || tag.Artist() != "Артист" || tag.Album() != "Альбом" || tag.Year() != "2024" ||
		len(tag.GetFrames(tag.CommonID("Attached picture"))) != 1 {
		t.Fatalf("tags %q %q %q %q", tag.Title(), tag.Artist(), tag.Album(), tag.Year())
	}
	if tf := tag.GetTextFrame(tag.CommonID("Track number/Position in set")); tf.Text != "3" {
		t.Fatalf("track %q", tf.Text)
	}
}

// FLACBlocks are a FLAC's comment and picture blocks, the last one flagged as the last.
func TestFLACBlocks(t *testing.T) {
	b, err := FLACBlocks(info)
	if err != nil {
		t.Fatal(err)
	}
	data, audio := minimalFLAC()
	// STREAMINFO, no longer last, then our blocks, then the audio.
	file := append([]byte("fLaC\x00\x00\x00\x22"), data[8:8+34]...)
	file = append(append(file, b...), audio...)
	path := filepath.Join(t.TempDir(), "f.flac")
	os.WriteFile(path, file, 0o644)
	f, err := flac.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Meta) != 3 || f.Meta[1].Type != flac.VorbisComment || f.Meta[2].Type != flac.Picture {
		t.Fatalf("blocks %d", len(f.Meta))
	}
	cmts, _ := flacvorbis.ParseFromMetaDataBlock(*f.Meta[1])
	if got, _ := cmts.Get("TITLE"); len(got) != 1 || got[0] != "Песня" {
		t.Fatalf("title %v", got)
	}
}

// The album artist and disc number are written as TPE2 and TPOS in an MP3 and as ALBUMARTIST and
// DISCNUMBER in a FLAC, and left out when empty.
func TestTagsAlbumArtistAndDisc(t *testing.T) {
	dir := t.TempDir()
	for _, with := range []bool{true, false} {
		in := Info{Title: "T"}
		if with {
			in.AlbumArtist, in.Disc = "Band", 2
		}
		mp3 := filepath.Join(dir, fmt.Sprint("a", with, ".mp3.part"))
		os.WriteFile(mp3, make([]byte, 2000), 0o644)
		if err := Write(mp3, in); err != nil {
			t.Fatal(err)
		}
		id3b, err := ID3(in)
		if err != nil {
			t.Fatal(err)
		}
		mp3b := filepath.Join(dir, fmt.Sprint("b", with, ".mp3"))
		os.WriteFile(mp3b, append(id3b, make([]byte, 2000)...), 0o644)
		for _, p := range []string{mp3, mp3b} {
			tag, err := id3v2.Open(p, id3v2.Options{Parse: true})
			if err != nil {
				t.Fatal(err)
			}
			aa, disc := tag.GetTextFrame("TPE2").Text, tag.GetTextFrame("TPOS").Text
			tag.Close()
			if with && (aa != "Band" || disc != "2") || !with && (aa != "" || disc != "") {
				t.Errorf("%s: with %v: TPE2 %q TPOS %q", filepath.Base(p), with, aa, disc)
			}
		}

		data, _ := minimalFLAC()
		fl := filepath.Join(dir, fmt.Sprint("c", with, ".flac.part"))
		os.WriteFile(fl, data, 0o644)
		if err := Write(fl, in); err != nil {
			t.Fatal(err)
		}
		blocks, err := FLACBlocks(in)
		if err != nil {
			t.Fatal(err)
		}
		fb := filepath.Join(dir, fmt.Sprint("d", with, ".flac"))
		_, audio := minimalFLAC()
		file := append([]byte("fLaC\x00\x00\x00\x22"), data[8:8+34]...)
		os.WriteFile(fb, append(append(file, blocks...), audio...), 0o644)
		for _, p := range []string{fl, fb} {
			f, err := flac.ParseFile(p)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range f.Meta {
				if m.Type != flac.VorbisComment {
					continue
				}
				cmts, _ := flacvorbis.ParseFromMetaDataBlock(*m)
				aa, _ := cmts.Get("ALBUMARTIST")
				disc, _ := cmts.Get("DISCNUMBER")
				if with && (len(aa) != 1 || aa[0] != "Band" || len(disc) != 1 || disc[0] != "2") || !with && (len(aa) != 0 || len(disc) != 0) {
					t.Errorf("%s: with %v: ALBUMARTIST %v DISCNUMBER %v", filepath.Base(p), with, aa, disc)
				}
			}
		}
	}
}

// The genre is written as TCON in an MP3 and as GENRE in a FLAC, and left out when empty.
func TestGenre(t *testing.T) {
	dir := t.TempDir()
	for _, genre := range []string{"Audiobook", ""} {
		in := Info{Title: "t", Genre: genre}
		id3b, err := ID3(in)
		if err != nil {
			t.Fatal(err)
		}
		mp3 := filepath.Join(dir, "g"+genre+".mp3")
		os.WriteFile(mp3, append(id3b, make([]byte, 2000)...), 0o644)
		tag, err := id3v2.Open(mp3, id3v2.Options{Parse: true})
		if err != nil {
			t.Fatal(err)
		}
		if tag.Genre() != genre {
			t.Errorf("mp3 genre %q, want %q", tag.Genre(), genre)
		}
		if n := len(tag.GetFrames(tag.CommonID("Content type"))); (n == 1) != (genre != "") {
			t.Errorf("mp3 genre frames %d for %q", n, genre)
		}
		tag.Close()

		blocks, err := FLACBlocks(in)
		if err != nil {
			t.Fatal(err)
		}
		data, audio := minimalFLAC()
		file := append([]byte("fLaC\x00\x00\x00\x22"), data[8:8+34]...)
		fl := filepath.Join(dir, "g"+genre+".flac")
		os.WriteFile(fl, append(append(file, blocks...), audio...), 0o644)
		f, err := flac.ParseFile(fl)
		if err != nil {
			t.Fatal(err)
		}
		cmts, _ := flacvorbis.ParseFromMetaDataBlock(*f.Meta[1])
		got, _ := cmts.Get("GENRE")
		if genre == "" && len(got) != 0 || genre != "" && (len(got) != 1 || got[0] != genre) {
			t.Errorf("flac genre %v, want %q", got, genre)
		}
	}
}
