// Package doctest builds small OLE2 compound files and Word 97 documents for tests.
package doctest

import (
	"encoding/binary"
	"unicode/utf16"
)

const (
	sectorSize = 512
	miniSize   = 64
	cutoff     = 4096
	endMark    = 0xFFFFFFFE
	freeMark   = 0xFFFFFFFF
	fatMark    = 0xFFFFFFFD
	difMark    = 0xFFFFFFFC
)

// Stream is a named stream of a compound file.
type Stream struct {
	Name string
	Data []byte
	// Orphan keeps the entry in the directory but out of the root's tree, as an embedded
	// storage's streams are.
	Orphan bool
}

func ceil(n, per int) int { return (n + per - 1) / per }

// CFB writes a compound file with the streams in its root. Streams under 4096 bytes go into
// the mini stream, the others into regular sectors, as in a real file.
func CFB(streams ...Stream) []byte {
	var miniData []byte
	var miniFAT []uint32
	miniStart := make([]uint32, len(streams))
	bigSectors := 0
	for i, s := range streams {
		switch {
		case len(s.Data) == 0:
			miniStart[i] = endMark
		case len(s.Data) < cutoff:
			first := len(miniFAT)
			miniStart[i] = uint32(first)
			count := ceil(len(s.Data), miniSize)
			for j := 0; j < count; j++ {
				if j == count-1 {
					miniFAT = append(miniFAT, endMark)
				} else {
					miniFAT = append(miniFAT, uint32(first+j+1))
				}
			}
			padded := make([]byte, count*miniSize)
			copy(padded, s.Data)
			miniData = append(miniData, padded...)
		default:
			bigSectors += ceil(len(s.Data), sectorSize)
		}
	}

	dirSectors := ceil((1+len(streams))*128, sectorSize)
	miniFATSectors := ceil(len(miniFAT)*4, sectorSize)
	miniSectors := ceil(len(miniData), sectorSize)
	other := dirSectors + miniFATSectors + miniSectors + bigSectors

	fats, difs := 1, 0
	for {
		needFats := ceil(other+fats+difs, sectorSize/4)
		needDifs := 0
		if needFats > 109 {
			needDifs = ceil(needFats-109, sectorSize/4-1)
		}
		if needFats == fats && needDifs == difs {
			break
		}
		fats, difs = needFats, needDifs
	}

	total := fats + difs + other
	fat := make([]uint32, fats*sectorSize/4)
	for i := range fat {
		fat[i] = freeMark
	}
	chain := func(start, count int) uint32 {
		if count == 0 {
			return endMark
		}
		for i := 0; i < count; i++ {
			if i == count-1 {
				fat[start+i] = endMark
			} else {
				fat[start+i] = uint32(start + i + 1)
			}
		}

		return uint32(start)
	}
	for i := 0; i < fats; i++ {
		fat[i] = fatMark
	}
	for i := 0; i < difs; i++ {
		fat[fats+i] = difMark
	}

	next := fats + difs
	dirStart := chain(next, dirSectors)
	next += dirSectors
	miniFATStart := chain(next, miniFATSectors)
	next += miniFATSectors
	miniStreamStart := chain(next, miniSectors)
	next += miniSectors

	file := make([]byte, sectorSize*(1+total))
	put := func(sector int, data []byte) { copy(file[sectorSize*(1+sector):], data) }

	bigStart := make([]uint32, len(streams))
	for i, s := range streams {
		if len(s.Data) >= cutoff {
			count := ceil(len(s.Data), sectorSize)
			bigStart[i] = chain(next, count)
			put(next, s.Data)
			next += count
		}
	}

	header := file[:sectorSize]
	copy(header, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})
	binary.LittleEndian.PutUint16(header[0x18:], 0x3E)
	binary.LittleEndian.PutUint16(header[0x1A:], 3)
	binary.LittleEndian.PutUint16(header[0x1C:], 0xFFFE)
	binary.LittleEndian.PutUint16(header[0x1E:], 9)
	binary.LittleEndian.PutUint16(header[0x20:], 6)
	binary.LittleEndian.PutUint32(header[0x2C:], uint32(fats))
	binary.LittleEndian.PutUint32(header[0x30:], dirStart)
	binary.LittleEndian.PutUint32(header[0x38:], cutoff)
	binary.LittleEndian.PutUint32(header[0x3C:], miniFATStart)
	binary.LittleEndian.PutUint32(header[0x40:], uint32(miniFATSectors))
	if difs > 0 {
		binary.LittleEndian.PutUint32(header[0x44:], uint32(fats))
	} else {
		binary.LittleEndian.PutUint32(header[0x44:], endMark)
	}
	binary.LittleEndian.PutUint32(header[0x48:], uint32(difs))
	for i := 0; i < 109; i++ {
		id := uint32(freeMark)
		if i < fats {
			id = uint32(i)
		}
		binary.LittleEndian.PutUint32(header[0x4C+4*i:], id)
	}

	for d := 0; d < difs; d++ {
		sector := make([]byte, sectorSize)
		for j := 0; j < sectorSize/4; j++ {
			id := uint32(freeMark)
			if j < sectorSize/4-1 {
				if n := 109 + d*(sectorSize/4-1) + j; n < fats {
					id = uint32(n)
				}
			} else if d < difs-1 {
				id = uint32(fats + d + 1)
			} else {
				id = endMark
			}
			binary.LittleEndian.PutUint32(sector[4*j:], id)
		}
		put(fats+d, sector)
	}

	fatBytes := make([]byte, len(fat)*4)
	for i, v := range fat {
		binary.LittleEndian.PutUint32(fatBytes[4*i:], v)
	}
	for i := 0; i < fats; i++ {
		put(i, fatBytes[i*sectorSize:(i+1)*sectorSize])
	}

	dir := make([]byte, dirSectors*sectorSize)
	writeEntry := func(i int, name string, kind byte, start uint32, size int, child, right uint32) {
		e := dir[i*128 : (i+1)*128]
		units := utf16.Encode([]rune(name))
		for j, u := range units {
			binary.LittleEndian.PutUint16(e[2*j:], u)
		}
		binary.LittleEndian.PutUint16(e[0x40:], uint16((len(units)+1)*2))
		e[0x42] = kind
		e[0x43] = 1
		binary.LittleEndian.PutUint32(e[0x44:], freeMark)
		binary.LittleEndian.PutUint32(e[0x48:], right)
		binary.LittleEndian.PutUint32(e[0x4C:], child)
		binary.LittleEndian.PutUint32(e[0x74:], start)
		binary.LittleEndian.PutUint32(e[0x78:], uint32(size))
	}
	var linked []int
	for i, s := range streams {
		if !s.Orphan {
			linked = append(linked, i)
		}
	}
	rootChild := uint32(freeMark)
	if len(linked) > 0 {
		rootChild = uint32(linked[0] + 1)
	}
	writeEntry(0, "Root Entry", 5, miniStreamStart, len(miniData), rootChild, freeMark)
	for i, s := range streams {
		start := bigStart[i]
		if len(s.Data) < cutoff {
			start = miniStart[i]
		}
		right := uint32(freeMark)
		for k, id := range linked {
			if id == i && k < len(linked)-1 {
				right = uint32(linked[k+1] + 1)
			}
		}
		writeEntry(1+i, s.Name, 2, start, len(s.Data), freeMark, right)
	}
	for i := len(streams) + 1; i < dirSectors*4; i++ {
		binary.LittleEndian.PutUint32(dir[i*128+0x44:], freeMark)
		binary.LittleEndian.PutUint32(dir[i*128+0x48:], freeMark)
		binary.LittleEndian.PutUint32(dir[i*128+0x4C:], freeMark)
	}
	put(int(dirStart), dir)

	if miniFATSectors > 0 {
		raw := make([]byte, miniFATSectors*sectorSize)
		for i := range raw {
			raw[i] = 0xFF
		}
		for i, v := range miniFAT {
			binary.LittleEndian.PutUint32(raw[4*i:], v)
		}
		put(int(miniFATStart), raw)
	}
	if miniSectors > 0 {
		put(int(miniStreamStart), miniData)
	}

	return file
}

// Doc describes a Word 97 document. The parts are laid out in the order of the file: body,
// footnotes, headers, comments, endnotes. Every character must be in the Basic Multilingual
// Plane, so that a character is one UTF-16 unit.
type Doc struct {
	Main, Footnotes, Headers, Comments, Endnotes string
	// TextBoxes is the text of the text boxes, which comes after the endnotes.
	TextBoxes string

	// Compress stores the first half of the text as 8-bit characters; it needs Latin-1 text there.
	Compress bool
	// Table1 puts the piece table in the 1Table stream.
	Table1 bool
	// Encrypted sets the encryption flag.
	Encrypted bool
	// NFib overrides the format version, which is 0x0112 (Word 2003) by default.
	NFib uint16
	// Prc puts a property modifier ahead of the text pieces, as Word does after a fast save.
	Prc bool
	// Pad grows the WordDocument stream so that it is not a mini stream.
	Pad int
}

func units(s string) []uint16 { return utf16.Encode([]rune(s)) }

// Streams returns the WordDocument and table streams.
func (d Doc) Streams() []Stream {
	parts := []string{d.Main, d.Footnotes, d.Headers, d.Comments, d.Endnotes, d.TextBoxes}
	var all []uint16
	var counts []int
	for _, p := range parts {
		u := units(p)
		counts = append(counts, len(u))
		all = append(all, u...)
	}

	half := len(all) / 2
	first, second := all[:half], all[half:]
	const base = 0x400

	var text []byte
	firstFC := uint32(base)
	if d.Compress {
		firstFC = uint32(base*2) | 0x40000000
		for _, u := range first {
			text = append(text, byte(u))
		}
	} else {
		for _, u := range first {
			text = binary.LittleEndian.AppendUint16(text, u)
		}
	}
	secondOffset := base + len(text)
	for _, u := range second {
		text = binary.LittleEndian.AppendUint16(text, u)
	}

	word := make([]byte, base+len(text)+d.Pad)
	copy(word[base:], text)

	nfib := d.NFib
	if nfib == 0 {
		nfib = 0x0112
	}
	binary.LittleEndian.PutUint16(word[0:], 0xA5EC)
	binary.LittleEndian.PutUint16(word[2:], nfib)
	var flags uint16
	if d.Table1 {
		flags |= 0x0200
	}
	if d.Encrypted {
		flags |= 0x0100
	}
	binary.LittleEndian.PutUint16(word[0x0A:], flags)
	binary.LittleEndian.PutUint16(word[0x20:], 14)
	binary.LittleEndian.PutUint16(word[0x3E:], 22)
	for i, n := range counts {
		// Body, footnotes, headers, then comments and endnotes after the macro slot.
		slot := []int{3, 4, 5, 7, 8, 9}[i]
		binary.LittleEndian.PutUint32(word[0x40+4*slot:], uint32(n))
	}
	binary.LittleEndian.PutUint16(word[0x98:], 93)

	var clx []byte
	if d.Prc {
		clx = append(clx, 0x01, 0x02, 0x00, 0xAA, 0xBB)
	}
	pieces := 2
	plc := make([]byte, 0, 4*(pieces+1)+8*pieces)
	for _, cp := range []int{0, half, len(all)} {
		plc = binary.LittleEndian.AppendUint32(plc, uint32(cp))
	}
	for _, fc := range []uint32{firstFC, uint32(secondOffset)} {
		plc = binary.LittleEndian.AppendUint16(plc, 0)
		plc = binary.LittleEndian.AppendUint32(plc, fc)
		plc = binary.LittleEndian.AppendUint16(plc, 0)
	}
	clx = append(clx, 0x02)
	clx = binary.LittleEndian.AppendUint32(clx, uint32(len(plc)))
	clx = append(clx, plc...)

	binary.LittleEndian.PutUint32(word[0x1A2:], 0)
	binary.LittleEndian.PutUint32(word[0x1A6:], uint32(len(clx)))

	name := "0Table"
	if d.Table1 {
		name = "1Table"
	}

	return []Stream{{Name: "WordDocument", Data: word}, {Name: name, Data: clx}}
}

// File writes the document as a compound file.
func (d Doc) File() []byte { return CFB(d.Streams()...) }
