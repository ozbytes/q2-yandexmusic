// Package mp4flactest builds small MP4 files holding a FLAC track, for tests of code that reads
// Yandex Music's lossless songs.
package mp4flactest

import (
	"bytes"
	"encoding/binary"
)

// Box is an MP4 box: size, type, then body.
func Box(typ string, body ...[]byte) []byte {
	b := bytes.Join(body, nil)
	out := make([]byte, 8, 8+len(b))
	binary.BigEndian.PutUint32(out, uint32(8+len(b)))
	copy(out[4:], typ)
	return append(out, b...)
}

func u32(vs ...uint32) []byte {
	b := make([]byte, 4*len(vs))
	for i, v := range vs {
		binary.BigEndian.PutUint32(b[4*i:], v)
	}
	return b
}

func u64(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

// StreamInfo is a STREAMINFO block, flagged last or not.
func StreamInfo(last bool) []byte {
	h := byte(0)
	if last {
		h = 0x80
	}
	return append([]byte{h, 0, 0, 34}, bytes.Repeat([]byte{0x11}, 34)...)
}

// Frame is a fake FLAC frame of n bytes starting with the sync code, tagged with b.
func Frame(n int, b byte) []byte {
	f := bytes.Repeat([]byte{b}, n)
	f[0], f[1] = 0xFF, 0xF8
	return f
}

// MP4 builds an MP4 holding one FLAC track whose samples sit in chunks at the given gaps. dfLa
// holds blocks; chunks lists each chunk's samples; gap is the filler before each chunk; co64 uses
// 64-bit chunk offsets.
func MP4(blocks []byte, chunks [][][]byte, gap int, co64 bool) []byte {
	var sizes []uint32
	stsc := []uint32{uint32(len(chunks))}
	for i, c := range chunks {
		for _, s := range c {
			sizes = append(sizes, uint32(len(s)))
		}
		stsc = append(stsc, uint32(i+1), uint32(len(c)), 1)
	}
	build := func(offsets []uint64) []byte {
		var co []byte
		if co64 {
			co = u32(0, uint32(len(offsets)))
			for _, o := range offsets {
				co = append(co, u64(o)...)
			}
			co = Box("co64", co)
		} else {
			co = u32(0, uint32(len(offsets)))
			for _, o := range offsets {
				co = append(co, u32(uint32(o))...)
			}
			co = Box("stco", co)
		}
		entry := Box("fLaC", make([]byte, 28), Box("dfLa", u32(0), blocks))
		stbl := Box("stbl", Box("stsd", u32(0, 1), entry), Box("stsz", u32(0, 0, uint32(len(sizes))), u32(sizes...)),
			Box("stsc", u32(append([]uint32{0}, stsc...)...)), co)
		return Box("moov", Box("trak", Box("mdia", Box("minf", stbl))))
	}
	ftyp := Box("ftyp", []byte("isom\x00\x00\x02\x00"))
	moov := build(make([]uint64, len(chunks))) // the same size whatever the offsets
	pos := uint64(len(ftyp) + len(moov) + 8)
	var mdat []byte
	var offsets []uint64
	for _, c := range chunks {
		mdat = append(mdat, bytes.Repeat([]byte{0xEE}, gap)...)
		offsets = append(offsets, pos+uint64(len(mdat)))
		for _, s := range c {
			mdat = append(mdat, s...)
		}
	}
	return bytes.Join([][]byte{ftyp, build(offsets), Box("mdat", mdat)}, nil)
}

// MP4Entries is MP4 with the sample-to-chunk table given as (first chunk, samples per chunk)
// entries, as real files group chunks. MP4 builds an MP4 holding one FLAC track whose samples sit in chunks at the given gaps. dfLa
// holds blocks; chunks lists each chunk's samples; gap is the filler before each chunk; co64 uses
// 64-bit chunk offsets.
func MP4Entries(blocks []byte, chunks [][][]byte, gap int, entries [][2]uint32) []byte {
	co64 := false
	var sizes []uint32
	stsc := []uint32{uint32(len(entries))}
	for _, c := range chunks {
		for _, s := range c {
			sizes = append(sizes, uint32(len(s)))
		}
	}
	for _, e := range entries {
		stsc = append(stsc, e[0], e[1], 1)
	}
	build := func(offsets []uint64) []byte {
		var co []byte
		if co64 {
			co = u32(0, uint32(len(offsets)))
			for _, o := range offsets {
				co = append(co, u64(o)...)
			}
			co = Box("co64", co)
		} else {
			co = u32(0, uint32(len(offsets)))
			for _, o := range offsets {
				co = append(co, u32(uint32(o))...)
			}
			co = Box("stco", co)
		}
		entry := Box("fLaC", make([]byte, 28), Box("dfLa", u32(0), blocks))
		stbl := Box("stbl", Box("stsd", u32(0, 1), entry), Box("stsz", u32(0, 0, uint32(len(sizes))), u32(sizes...)),
			Box("stsc", u32(append([]uint32{0}, stsc...)...)), co)
		return Box("moov", Box("trak", Box("mdia", Box("minf", stbl))))
	}
	ftyp := Box("ftyp", []byte("isom\x00\x00\x02\x00"))
	moov := build(make([]uint64, len(chunks))) // the same size whatever the offsets
	pos := uint64(len(ftyp) + len(moov) + 8)
	var mdat []byte
	var offsets []uint64
	for _, c := range chunks {
		mdat = append(mdat, bytes.Repeat([]byte{0xEE}, gap)...)
		offsets = append(offsets, pos+uint64(len(mdat)))
		for _, s := range c {
			mdat = append(mdat, s...)
		}
	}
	return bytes.Join([][]byte{ftyp, build(offsets), Box("mdat", mdat)}, nil)
}
