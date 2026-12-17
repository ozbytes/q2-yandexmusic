// Package tags writes a song's title, artist, album, year, track number and cover into an MP3
// (ID3v2) or FLAC (Vorbis comments and a picture), so Q2 Pod's Now Playing can show them. Adapted
// from q2-deezer's internal/deezer/tags.go, which the Q2 has run for a long time.
package tags

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bogem/id3v2/v2"
	"github.com/go-flac/flacpicture"
	"github.com/go-flac/flacvorbis"
	flac "github.com/go-flac/go-flac"
)

// Info is what a song is tagged with. Zero values are left out; Cover is JPEG bytes, or nil.
type Info struct {
	Title, Artist, Album string
	AlbumArtist          string // the album's artist, for grouping songs on the album
	Genre                string
	Year, Track, Disc    int
	Cover                []byte
	Lyrics               string // "[mm:ss.xx] line" a line when timed, else plain text; "" for none
}

// Write tags the file at path, choosing the format by its extension under a trailing ".part" (a
// song is tagged before it is renamed into place). On an error the audio is left untouched.
func Write(path string, info Info) error { return WriteContext(context.Background(), path, info) }

// WriteContext is Write, given up when ctx ends: a FLAC's copy stops and its temporary file goes,
// so stopping the app (USB storage gives it 3 s) never waits for a whole song to be copied.
// ponytail: an MP3's tag is saved by id3v2 in one copy that can't be stopped part way; writing the
// tag ahead of the audio while downloading would remove that copy.
func WriteContext(ctx context.Context, path string, info Info) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSuffix(path, ".part")), ".flac") {
		return writeFLAC(ctx, path, info)
	}
	return writeMP3(path, info)
}

func writeMP3(path string, info Info) (err error) {
	tag, err := id3v2.Open(path, id3v2.Options{Parse: false})
	if err != nil {
		return fmt.Errorf("id3v2 open: %w", err)
	}
	// Close flushes the write Save did: report its error when Save itself succeeded.
	defer func() {
		if cerr := tag.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("id3v2 close: %w", cerr)
		}
	}()
	tag.SetDefaultEncoding(id3v2.EncodingUTF8)
	tag.SetTitle(info.Title)
	tag.SetArtist(info.Artist)
	tag.SetAlbum(info.Album)
	if info.Year > 0 {
		tag.SetYear(fmt.Sprint(info.Year))
	}
	if info.Track > 0 {
		tag.AddTextFrame(tag.CommonID("Track number/Position in set"), id3v2.EncodingUTF8, fmt.Sprint(info.Track))
	}
	if info.AlbumArtist != "" {
		tag.AddTextFrame(tag.CommonID("Band/Orchestra/Accompaniment"), id3v2.EncodingUTF8, info.AlbumArtist)
	}
	if info.Disc > 0 {
		tag.AddTextFrame(tag.CommonID("Part of a set"), id3v2.EncodingUTF8, fmt.Sprint(info.Disc))
	}
	if info.Lyrics != "" { // USLT, which TagLib (Q2 Pod's) reads as LYRICS; "XXX" is no language
		tag.AddUnsynchronisedLyricsFrame(id3v2.UnsynchronisedLyricsFrame{Encoding: id3v2.EncodingUTF8,
			Language: "XXX", Lyrics: info.Lyrics})
	}
	if len(info.Cover) > 0 {
		tag.AddAttachedPicture(id3v2.PictureFrame{Encoding: id3v2.EncodingUTF8, MimeType: "image/jpeg",
			PictureType: id3v2.PTFrontCover, Description: "Front cover", Picture: info.Cover})
	}
	if err := tag.Save(); err != nil {
		return fmt.Errorf("id3v2 save: %w", err)
	}
	return nil
}

// writeFLAC reads only the metadata blocks and copies the audio after them across, never holding
// it: building the whole tagged file in memory ran the Q2 (128 MB, no swap) out of memory in
// q2-deezer. The tagged copy is written beside the file and renamed over it only when whole.
func writeFLAC(ctx context.Context, path string, info Info) error {
	src, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("flac open: %w", err)
	}
	defer src.Close()
	f, err := flac.ParseMetadata(src)
	if err != nil {
		return fmt.Errorf("flac parse: %w", err)
	}
	start := int64(4) // "fLaC", then each block's 4-byte header and its data
	for _, m := range f.Meta {
		start += 4 + int64(len(m.Data))
	}
	sync := make([]byte, 2)
	if _, err := src.ReadAt(sync, start); err != nil || sync[0] != 0xFF || sync[1]>>2 != 0x3E {
		return fmt.Errorf("flac parse: %w", flac.ErrorNoSyncCode)
	}

	// STREAMINFO stays first; earlier comments and pictures are replaced by ours.
	meta := make([]*flac.MetaDataBlock, 0, len(f.Meta)+2)
	if len(f.Meta) > 0 {
		meta = append(meta, f.Meta[0])
		for _, m := range f.Meta[1:] {
			if m.Type != flac.VorbisComment && m.Type != flac.Picture {
				meta = append(meta, m)
			}
		}
	}
	cmts := flacvorbis.New()
	var addErr error
	add := func(field, val string) {
		if addErr == nil && val != "" {
			addErr = cmts.Add(field, val)
		}
	}
	add(flacvorbis.FIELD_TITLE, info.Title)
	add(flacvorbis.FIELD_ARTIST, info.Artist)
	add(flacvorbis.FIELD_ALBUM, info.Album)
	add("ALBUMARTIST", info.AlbumArtist)
	add("LYRICS", info.Lyrics)
	if info.Disc > 0 {
		add("DISCNUMBER", fmt.Sprint(info.Disc))
	}
	if info.Track > 0 {
		add(flacvorbis.FIELD_TRACKNUMBER, fmt.Sprint(info.Track))
	}
	if info.Year > 0 {
		add(flacvorbis.FIELD_DATE, fmt.Sprint(info.Year))
	}
	if addErr != nil {
		return fmt.Errorf("flac vorbis comment: %w", addErr)
	}
	cm := cmts.Marshal()
	meta = append(meta, &cm)
	if len(info.Cover) > 0 {
		if p, err := flacpicture.NewFromImageData(flacpicture.PictureTypeFrontCover, "Front cover", info.Cover, "image/jpeg"); err == nil {
			pm := p.Marshal()
			meta = append(meta, &pm)
		}
	}

	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tag-*")
	if err != nil {
		return fmt.Errorf("flac tag temp: %w", err)
	}
	werr := func() error {
		if _, err := tmp.Write([]byte("fLaC")); err != nil {
			return err
		}
		for i, m := range meta {
			if _, err := tmp.Write(m.Marshal(i == len(meta)-1)); err != nil {
				return err
			}
		}
		if _, err := src.Seek(start, io.SeekStart); err != nil {
			return err
		}
		_, err := io.Copy(tmp, ctxReader{ctx, src})
		return err
	}()
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("flac tag write: %w", werr)
	}
	os.Chmod(tmp.Name(), mode)
	src.Close() // Windows can't rename over an open file
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("flac tag rename: %w", err)
	}
	return nil
}

// ctxReader stops reading once ctx ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// ID3 is an ID3v2 tag for info, to write ahead of an MP3's audio: a song can then be written in
// one pass as it downloads, never copied again to tag it.
func ID3(info Info) ([]byte, error) {
	tag := id3v2.NewEmptyTag()
	tag.SetVersion(4)
	tag.SetDefaultEncoding(id3v2.EncodingUTF8)
	tag.SetTitle(info.Title)
	tag.SetArtist(info.Artist)
	tag.SetAlbum(info.Album)
	if info.Genre != "" {
		tag.SetGenre(info.Genre)
	}
	if info.Year > 0 {
		tag.SetYear(fmt.Sprint(info.Year))
	}
	if info.Track > 0 {
		tag.AddTextFrame(tag.CommonID("Track number/Position in set"), id3v2.EncodingUTF8, fmt.Sprint(info.Track))
	}
	if info.AlbumArtist != "" {
		tag.AddTextFrame(tag.CommonID("Band/Orchestra/Accompaniment"), id3v2.EncodingUTF8, info.AlbumArtist)
	}
	if info.Disc > 0 {
		tag.AddTextFrame(tag.CommonID("Part of a set"), id3v2.EncodingUTF8, fmt.Sprint(info.Disc))
	}
	if info.Lyrics != "" { // USLT, which TagLib (Q2 Pod's) reads as LYRICS; "XXX" is no language
		tag.AddUnsynchronisedLyricsFrame(id3v2.UnsynchronisedLyricsFrame{Encoding: id3v2.EncodingUTF8,
			Language: "XXX", Lyrics: info.Lyrics})
	}
	if len(info.Cover) > 0 {
		tag.AddAttachedPicture(id3v2.PictureFrame{Encoding: id3v2.EncodingUTF8, MimeType: "image/jpeg",
			PictureType: id3v2.PTFrontCover, Description: "Front cover", Picture: info.Cover})
	}
	var b bytes.Buffer
	if _, err := tag.WriteTo(&b); err != nil {
		return nil, fmt.Errorf("id3v2: %w", err)
	}
	return b.Bytes(), nil
}

// FLACBlocks are a FLAC's VORBIS_COMMENT block for info and, with a cover, a PICTURE block,
// encoded with the last-block flag on the final one: what follows STREAMINFO when a FLAC is
// written in one pass.
func FLACBlocks(info Info) ([]byte, error) {
	cmts := flacvorbis.New()
	for _, f := range [][2]string{{flacvorbis.FIELD_TITLE, info.Title}, {flacvorbis.FIELD_ARTIST, info.Artist},
		{flacvorbis.FIELD_ALBUM, info.Album}, {"ALBUMARTIST", info.AlbumArtist}, {"GENRE", info.Genre},
		{"LYRICS", info.Lyrics}} {
		if f[1] != "" {
			if err := cmts.Add(f[0], f[1]); err != nil {
				return nil, err
			}
		}
	}
	if info.Disc > 0 {
		cmts.Add("DISCNUMBER", fmt.Sprint(info.Disc))
	}
	if info.Track > 0 {
		cmts.Add(flacvorbis.FIELD_TRACKNUMBER, fmt.Sprint(info.Track))
	}
	if info.Year > 0 {
		cmts.Add(flacvorbis.FIELD_DATE, fmt.Sprint(info.Year))
	}
	blocks := []flac.MetaDataBlock{cmts.Marshal()}
	if len(info.Cover) > 0 {
		if p, err := flacpicture.NewFromImageData(flacpicture.PictureTypeFrontCover, "Front cover", info.Cover, "image/jpeg"); err == nil {
			blocks = append(blocks, p.Marshal())
		}
	}
	var b bytes.Buffer
	for i := range blocks {
		b.Write(blocks[i].Marshal(i == len(blocks)-1))
	}
	return b.Bytes(), nil
}
