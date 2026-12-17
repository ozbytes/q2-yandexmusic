// Package mp4flac turns an MP4 holding one FLAC track, as Yandex Music sends its lossless songs,
// into a plain FLAC stream while it is read: the FLAC header from the MP4's dfLa box, then each
// frame the sample table names, in order. Q2 Pod tags and plays plain FLAC; the MP4 would need
// tagging by another tool after the download, a second copy of a 30 MB song on the card.
//
// The MP4 must have its moov box before the audio (Yandex's do), so the sample table is known
// before the frames go by; one whose moov comes after is refused rather than held in memory.
package mp4flac

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
)

var (
	// ErrNotFLAC is an MP4 whose track isn't FLAC.
	ErrNotFLAC = errors.New("mp4flac: no FLAC track")
	// ErrLayout is an MP4 laid out in a way this can't stream: the audio before the sample table,
	// samples out of order, or a table that doesn't add up.
	ErrLayout = errors.New("mp4flac: unsupported MP4 layout")
)

// maxMoov bounds the sample table held in memory: about 50 KB for a five-minute song.
const maxMoov = 4 << 20

// maxSamples bounds a fixed-size sample table, which a count alone describes: a five-minute song
// has a few thousand samples.
const maxSamples = 1 << 20

// Convert reads the MP4 from r and writes the FLAC to w: "fLaC", dfLa's metadata blocks
// (STREAMINFO first; with extra given, any comment and picture blocks dropped and extra appended,
// extra's last block flagged as the last), then the frames. It returns the bytes written. The rest
// of r is read to its end, so a download feeding it completes and is checked.
func Convert(r io.Reader, w io.Writer, extra []byte) (int64, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var pos int64 // bytes of r read so far
	var samples []span
	var written int64
	for {
		size, typ, hdr, err := readHeader(br)
		if err == io.EOF {
			break
		}
		if err != nil {
			return written, err
		}
		pos += hdr
		body := size - hdr
		switch {
		case typ == "moov" && samples == nil:
			if body > maxMoov || body < 0 {
				return written, fmt.Errorf("%w: moov of %d bytes", ErrLayout, body)
			}
			moov := make([]byte, body)
			if _, err := io.ReadFull(br, moov); err != nil {
				return written, err
			}
			pos += body
			blocks, sp, err := parseMoov(moov)
			if err != nil {
				return written, err
			}
			samples = sp
			head, err := header(blocks, extra)
			if err != nil {
				return written, err
			}
			n, err := w.Write(head)
			written += int64(n)
			if err != nil {
				return written, err
			}
		case typ == "mdat" && samples == nil:
			return written, fmt.Errorf("%w: audio before the sample table", ErrLayout)
		case typ == "mdat":
			end := pos + body
			if size == 0 { // to the end of the file
				end = -1
			}
			for len(samples) > 0 && (end < 0 || samples[0].off < end) {
				s := samples[0]
				if s.off < pos {
					return written, fmt.Errorf("%w: samples overlap", ErrLayout)
				}
				if end >= 0 && s.off+s.size > end {
					return written, fmt.Errorf("%w: a sample runs past its mdat", ErrLayout)
				}
				if _, err := io.CopyN(io.Discard, br, s.off-pos); err != nil {
					return written, noEOF(err)
				}
				n, err := io.CopyN(w, br, s.size)
				written += n
				pos = s.off + n
				if err != nil {
					return written, noEOF(err)
				}
				samples = samples[1:]
			}
			if end < 0 {
				if _, err := io.Copy(io.Discard, br); err != nil {
					return written, err
				}
				break
			}
			if _, err := io.CopyN(io.Discard, br, end-pos); err != nil {
				return written, noEOF(err)
			}
			pos = end
		default:
			if size == 0 {
				_, err := io.Copy(io.Discard, br)
				return written, err
			}
			if _, err := io.CopyN(io.Discard, br, body); err != nil {
				return written, noEOF(err)
			}
			pos += body
		}
		if size == 0 {
			break
		}
	}
	if samples == nil {
		return written, ErrNotFLAC
	}
	if len(samples) > 0 {
		return written, fmt.Errorf("%w: %d samples missing", ErrLayout, len(samples))
	}
	return written, nil
}

// noEOF is an end of input part way through a box: a cut-off file.
func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// readHeader reads a box header: its whole size (0 for "to the end"), type and header length.
func readHeader(r io.Reader) (size int64, typ string, hdr int64, err error) {
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		if err == io.ErrUnexpectedEOF {
			return 0, "", 0, err
		}
		return 0, "", 0, err
	}
	size, typ, hdr = int64(binary.BigEndian.Uint32(b[:4])), string(b[4:]), 8
	if size == 1 {
		var big [8]byte
		if _, err := io.ReadFull(r, big[:]); err != nil {
			return 0, "", 0, noEOF(err)
		}
		size, hdr = int64(binary.BigEndian.Uint64(big[:])), 16
	}
	if size < 0 || size != 0 && size < hdr {
		return 0, "", 0, fmt.Errorf("%w: a box of %d bytes", ErrLayout, size)
	}
	return size, typ, hdr, nil
}

// span is a sample's place in the file.
type span struct{ off, size int64 }

// children are the boxes in b, by type, first of each.
func children(b []byte) map[string][]byte {
	out := map[string][]byte{}
	for len(b) >= 8 {
		size, typ, hdr := int64(binary.BigEndian.Uint32(b)), string(b[4:8]), int64(8)
		if size == 1 && len(b) >= 16 {
			size, hdr = int64(binary.BigEndian.Uint64(b[8:])), 16
		}
		if size == 0 {
			size = int64(len(b))
		}
		if size < hdr || size > int64(len(b)) {
			break
		}
		if _, seen := out[typ]; !seen {
			out[typ] = b[hdr:size]
		}
		b = b[size:]
	}
	return out
}

// parseMoov finds the FLAC track's dfLa blocks and its samples' places, in file order.
func parseMoov(moov []byte) ([]byte, []span, error) {
	stbl := children(children(children(children(children(moov)["trak"])["mdia"])["minf"])["stbl"])
	stsd := stbl["stsd"]
	if len(stsd) < 8 {
		return nil, nil, ErrNotFLAC
	}
	entry := children(stsd[8:])["fLaC"] // after version, flags and the entry count
	if len(entry) < 28 {
		return nil, nil, ErrNotFLAC
	}
	dfla := children(entry[28:])["dfLa"] // after the audio sample entry's fields
	if len(dfla) < 4+4+34 {
		return nil, nil, ErrNotFLAC
	}
	blocks := dfla[4:] // after version and flags

	sizes, err := stszSizes(stbl["stsz"])
	if err != nil {
		return nil, nil, err
	}
	offsets, err := chunkOffsets(stbl["stco"], stbl["co64"])
	if err != nil {
		return nil, nil, err
	}
	stsc := stbl["stsc"]
	if len(stsc) < 8 {
		return nil, nil, fmt.Errorf("%w: no stsc", ErrLayout)
	}
	n := int64(binary.BigEndian.Uint32(stsc[4:]))
	if n == 0 || n > int64(len(stsc)-8)/12 {
		return nil, nil, fmt.Errorf("%w: short stsc", ErrLayout)
	}
	var spans []span
	s, k, per := 0, int64(0), 0
	for c := range offsets {
		// The samples per chunk come from the last entry whose first chunk is at most this one;
		// entries are in first-chunk order, so the walk moves forward only.
		for k < n && int64(binary.BigEndian.Uint32(stsc[8+12*k:])) <= int64(c+1) {
			per = int(binary.BigEndian.Uint32(stsc[8+12*k+4:]))
			k++
		}
		off := offsets[c]
		for j := 0; j < per && s < len(sizes); j++ {
			spans = append(spans, span{off, sizes[s]})
			off += sizes[s]
			s++
		}
	}
	if s != len(sizes) || len(spans) == 0 {
		return nil, nil, fmt.Errorf("%w: the sample table doesn't add up", ErrLayout)
	}
	if !sort.SliceIsSorted(spans, func(i, j int) bool { return spans[i].off < spans[j].off }) {
		return nil, nil, fmt.Errorf("%w: samples out of order", ErrLayout)
	}
	return blocks, spans, nil
}

func stszSizes(b []byte) ([]int64, error) {
	if len(b) < 12 {
		return nil, fmt.Errorf("%w: no stsz", ErrLayout)
	}
	fixed, n := int64(binary.BigEndian.Uint32(b[4:])), int64(binary.BigEndian.Uint32(b[8:]))
	// Counts come from the file: bounded before anything is made of them.
	if fixed != 0 && n > maxSamples || fixed == 0 && n > int64(len(b)-12)/4 {
		return nil, fmt.Errorf("%w: stsz counts %d samples", ErrLayout, n)
	}
	out := make([]int64, n)
	for i := range out {
		if fixed != 0 {
			out[i] = fixed
		} else {
			out[i] = int64(binary.BigEndian.Uint32(b[12+4*i:]))
		}
	}
	return out, nil
}

func chunkOffsets(stco, co64 []byte) ([]int64, error) {
	b, width := stco, int64(4)
	if b == nil {
		b, width = co64, 8
	}
	if len(b) < 8 {
		return nil, fmt.Errorf("%w: no chunk offsets", ErrLayout)
	}
	n := int64(binary.BigEndian.Uint32(b[4:]))
	if n > int64(len(b)-8)/width {
		return nil, fmt.Errorf("%w: chunk offsets count %d", ErrLayout, n)
	}
	out := make([]int64, n)
	for i := range out {
		if width == 8 {
			v := binary.BigEndian.Uint64(b[8+8*i:])
			if v > 1<<62 {
				return nil, fmt.Errorf("%w: chunk offset %d", ErrLayout, v)
			}
			out[i] = int64(v)
		} else {
			out[i] = int64(binary.BigEndian.Uint32(b[8+4*i:]))
		}
	}
	return out, nil
}

// header is "fLaC" and the metadata blocks: dfLa's, STREAMINFO first, then extra. With extra
// given, dfLa's comment and picture blocks are left out, as extra replaces them.
func header(blocks, extra []byte) ([]byte, error) {
	type block struct{ head, body []byte }
	var keep []block
	for len(blocks) > 0 {
		if len(blocks) < 4 {
			return nil, fmt.Errorf("%w: cut-off metadata block", ErrNotFLAC)
		}
		n := int(blocks[1])<<16 | int(blocks[2])<<8 | int(blocks[3])
		if len(blocks) < 4+n {
			return nil, fmt.Errorf("%w: cut-off metadata block", ErrNotFLAC)
		}
		typ, last := blocks[0]&0x7F, blocks[0]&0x80 != 0
		if !(len(extra) > 0 && (typ == 4 || typ == 6)) {
			keep = append(keep, block{blocks[:4], blocks[4 : 4+n]})
		}
		blocks = blocks[4+n:]
		if last {
			break
		}
	}
	if len(keep) == 0 || keep[0].head[0]&0x7F != 0 {
		return nil, fmt.Errorf("%w: STREAMINFO isn't first", ErrNotFLAC)
	}
	out := []byte("fLaC")
	for i, b := range keep {
		h := append([]byte(nil), b.head...)
		h[0] &= 0x7F
		if i == len(keep)-1 && len(extra) == 0 {
			h[0] |= 0x80
		}
		out = append(append(out, h...), b.body...)
	}
	return append(out, extra...), nil
}
