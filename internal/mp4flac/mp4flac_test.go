package mp4flac

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"testing"

	flac "github.com/go-flac/go-flac"

	"github.com/ozbytes/q2-yandexmusic/internal/mp4flac/mp4flactest"
)

func convert(t *testing.T, in, extra []byte) ([]byte, error) {
	t.Helper()
	var out bytes.Buffer
	n, err := Convert(bytes.NewReader(in), &out, extra)
	if err == nil && n != int64(out.Len()) {
		t.Fatalf("returned %d, wrote %d", n, out.Len())
	}
	return out.Bytes(), err
}

func TestConvertSimple(t *testing.T) {
	f1, f2, f3 := mp4flactest.Frame(10, 1), mp4flactest.Frame(20, 2), mp4flactest.Frame(15, 3)
	out, err := convert(t, mp4flactest.MP4(mp4flactest.StreamInfo(true), [][][]byte{{f1, f2, f3}}, 0, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Join([][]byte{[]byte("fLaC"), mp4flactest.StreamInfo(true), f1, f2, f3}, nil)
	if !bytes.Equal(out, want) {
		t.Fatalf("got %x\nwant %x", out, want)
	}
}

func TestConvertGaps(t *testing.T) {
	f1, f2, f3 := mp4flactest.Frame(10, 1), mp4flactest.Frame(20, 2), mp4flactest.Frame(15, 3)
	out, err := convert(t, mp4flactest.MP4(mp4flactest.StreamInfo(true), [][][]byte{{f1, f2}, {f3}}, 37, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := bytes.Join([][]byte{[]byte("fLaC"), mp4flactest.StreamInfo(true), f1, f2, f3}, nil); !bytes.Equal(out, want) {
		t.Fatalf("got %x", out)
	}
}

func TestConvertCo64(t *testing.T) {
	f1, f2 := mp4flactest.Frame(10, 1), mp4flactest.Frame(20, 2)
	out, err := convert(t, mp4flactest.MP4(mp4flactest.StreamInfo(true), [][][]byte{{f1}, {f2}}, 5, true), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := bytes.Join([][]byte{[]byte("fLaC"), mp4flactest.StreamInfo(true), f1, f2}, nil); !bytes.Equal(out, want) {
		t.Fatalf("got %x", out)
	}
}

// Extra blocks follow STREAMINFO, which stops being the last; dfLa's own comment is dropped.
func TestConvertExtra(t *testing.T) {
	comment := append([]byte{0x84, 0, 0, 3}, 'a', 'b', 'c') // VORBIS_COMMENT, last
	blocks := append(mp4flactest.StreamInfo(false), comment...)
	extra := append([]byte{0x84, 0, 0, 2}, 'x', 'y')
	f1 := mp4flactest.Frame(10, 1)
	out, err := convert(t, mp4flactest.MP4(blocks, [][][]byte{{f1}}, 0, false), extra)
	if err != nil {
		t.Fatal(err)
	}
	if want := bytes.Join([][]byte{[]byte("fLaC"), mp4flactest.StreamInfo(false), extra, f1}, nil); !bytes.Equal(out, want) {
		t.Fatalf("got %x", out)
	}
}

func TestConvertRejects(t *testing.T) {
	good := mp4flactest.MP4(mp4flactest.StreamInfo(true), [][][]byte{{mp4flactest.Frame(10, 1)}}, 0, false)
	ftypLen := 16 // ftyp box
	moovEnd := bytes.Index(good, []byte("mdat")) - 4
	moov, mdat := good[ftypLen:moovEnd], good[moovEnd:]
	if _, err := convert(t, append(append(append([]byte(nil), good[:ftypLen]...), mdat...), moov...), nil); !errors.Is(err, ErrLayout) {
		t.Errorf("mdat first: %v", err)
	}
	noFLAC := bytes.Replace(good, []byte("dfLa"), []byte("xxxx"), 1)
	if _, err := convert(t, noFLAC, nil); !errors.Is(err, ErrNotFLAC) {
		t.Errorf("no dfLa: %v", err)
	}
	if _, err := convert(t, good[:len(good)-3], nil); err == nil {
		t.Error("a cut-off sample converted")
	}
}

// TestConvertRealSample checks a lossless MP4 downloaded from Yandex (Q2_LOSSLESS_SAMPLE names it):
// the FLAC parses, and every frame the sample table names starts with a sync code and a header whose
// CRC-8 is right.
func TestConvertRealSample(t *testing.T) {
	path := os.Getenv("Q2_LOSSLESS_SAMPLE")
	if path == "" {
		t.Skip("set Q2_LOSSLESS_SAMPLE to a flac-mp4 from Yandex")
	}
	in, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := Convert(bytes.NewReader(in), &out, nil); err != nil {
		t.Fatal(err)
	}
	f, err := flac.ParseMetadata(bytes.NewReader(out.Bytes()))
	if err != nil || len(f.Meta) == 0 || f.Meta[0].Type != flac.StreamInfo {
		t.Fatalf("metadata: %v", err)
	}
	start := 4
	for _, m := range f.Meta {
		start += 4 + len(m.Data)
	}
	sizes := sampleSizes(t, in)
	pos, audio := start, out.Bytes()
	for i, n := range sizes {
		if !validFrameHeader(audio[pos:]) {
			t.Fatalf("frame %d at %d: bad header %x", i, pos, audio[pos:pos+8])
		}
		pos += int(n)
	}
	if pos != len(audio) {
		t.Fatalf("frames end at %d of %d", pos, len(audio))
	}
	t.Logf("%d frames, %d bytes of FLAC from %d of MP4", len(sizes), len(audio), len(in))
}

// sampleSizes reads stsz from an MP4 the plain way, apart from the code under test.
func sampleSizes(t *testing.T, in []byte) []uint32 {
	i := bytes.Index(in, []byte("stsz"))
	if i < 0 {
		t.Fatal("no stsz")
	}
	body := in[i+4:]
	if fixed := binary.BigEndian.Uint32(body[4:]); fixed != 0 {
		t.Fatal("fixed sample size")
	}
	n := binary.BigEndian.Uint32(body[8:])
	out := make([]uint32, n)
	for k := range out {
		out[k] = binary.BigEndian.Uint32(body[12+4*k:])
	}
	return out
}

// validFrameHeader checks a FLAC frame header's sync code and CRC-8 (polynomial 0x07).
func validFrameHeader(b []byte) bool {
	if len(b) < 6 || b[0] != 0xFF || b[1]&0xFE != 0xF8 {
		return false
	}
	n := 4
	// The frame or sample number, UTF-8 style: the lead byte's leading ones count its bytes.
	lead := b[n]
	extra := 0
	for m := byte(0x80); lead&m != 0 && extra < 7; m >>= 1 {
		extra++
	}
	if extra > 0 {
		extra--
	}
	n += 1 + extra
	switch b[2] >> 4 {
	case 6:
		n++
	case 7:
		n += 2
	}
	switch b[2] & 0x0F {
	case 12:
		n++
	case 13, 14:
		n += 2
	}
	if n >= len(b) {
		return false
	}
	crc := byte(0)
	for _, c := range b[:n] {
		crc ^= c
		for k := 0; k < 8; k++ {
			if crc&0x80 != 0 {
				crc = crc<<1 ^ 0x07
			} else {
				crc <<= 1
			}
		}
	}
	return crc == b[n]
}

// Counts in a damaged or hostile MP4 are checked before use: an error, never a crash or a huge
// allocation.
func TestConvertHostileCounts(t *testing.T) {
	good := mp4flactest.MP4(mp4flactest.StreamInfo(true), [][][]byte{{mp4flactest.Frame(10, 1)}}, 0, false)
	set := func(name string, at int, v uint32) []byte {
		b := append([]byte(nil), good...)
		i := bytes.Index(b, []byte(name)) + 4 // the box's body
		binary.BigEndian.PutUint32(b[i+at:], v)
		return b
	}
	cases := map[string][]byte{
		"stsz count, fixed size": set("stsz", 4, 1000), // a fixed size, then an enormous count
		"stsz count":             set("stsz", 8, 0xFFFFFFF0),
		"stco count":             set("stco", 4, 0xFFFFFFF0),
		"stsc count":             set("stsc", 4, 0x15555556), // 12*n overflows 32 bits
	}
	cases["stsz count, fixed size"] = func() []byte {
		b := set("stsz", 4, 1000)
		i := bytes.Index(b, []byte("stsz")) + 4
		binary.BigEndian.PutUint32(b[i+8:], 0xFFFFFFF0)
		return b
	}()
	for name, in := range cases {
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("%s: panic %v", name, p)
				}
			}()
			if _, err := convert(t, in, nil); err == nil {
				t.Errorf("%s: converted", name)
			}
		}()
	}
}

// A sample that runs past the end of its mdat is refused rather than filled with the next box.
func TestConvertSampleBeyondMdat(t *testing.T) {
	good := mp4flactest.MP4(mp4flactest.StreamInfo(true), [][][]byte{{mp4flactest.Frame(10, 1)}}, 0, false)
	b := append(append([]byte(nil), good...), mp4flactest.Box("free", make([]byte, 50))...)
	i := bytes.Index(b, []byte("stsz")) + 4
	binary.BigEndian.PutUint32(b[i+12:], 40) // the one sample now claims 40 bytes; mdat holds 10
	if _, err := convert(t, b, nil); !errors.Is(err, ErrLayout) {
		t.Fatalf("err %v", err)
	}
}

// Several chunks under one stsc entry, as real files have them.
func TestConvertOneStscEntry(t *testing.T) {
	f1, f2, f3, f4 := mp4flactest.Frame(10, 1), mp4flactest.Frame(11, 2), mp4flactest.Frame(12, 3), mp4flactest.Frame(13, 4)
	in := mp4flactest.MP4Entries(mp4flactest.StreamInfo(true), [][][]byte{{f1, f2}, {f3, f4}}, 7, [][2]uint32{{1, 2}})
	out, err := convert(t, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := bytes.Join([][]byte{[]byte("fLaC"), mp4flactest.StreamInfo(true), f1, f2, f3, f4}, nil); !bytes.Equal(out, want) {
		t.Fatalf("got %x", out)
	}
}
