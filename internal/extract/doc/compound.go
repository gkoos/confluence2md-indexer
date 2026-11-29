package doc

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

const (
	endOfChain = 0xFFFFFFFE
	headerSize = 512
	miniSector = 64

	typeStream = 2
	typeRoot   = 5
)

var compoundMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

func corrupt(message string) error {
	return extract.Fail(extract.ReasonCorrupt, errors.New(message))
}

// compound is an OLE2 compound file: sectors chained through a FAT, with small streams packed
// into a mini stream that is itself a stream of the root entry.
type compound struct {
	ctx        context.Context
	r          io.ReaderAt
	fileSize   int64
	sectorSize int64
	sectors    int64
	miniCutoff int64
	fat        []uint32
	miniFAT    []uint32
	entries    []entry

	mini       []byte
	miniLoaded bool
}

type entry struct {
	name               string
	kind               byte
	left, right, child uint32
	start              uint32
	size               int64
}

func openCompound(ctx context.Context, r io.ReaderAt, size int64) (*compound, error) {
	if size < headerSize {
		magic := make([]byte, len(compoundMagic))
		if n, _ := r.ReadAt(magic, 0); n < len(magic) || string(magic) != string(compoundMagic) {
			return nil, extract.Fail(extract.ReasonUnsupported, errors.New("the file is not an OLE2 compound file"))
		}

		return nil, corrupt("the file is shorter than a compound file header")
	}
	header := make([]byte, headerSize)
	if _, err := r.ReadAt(header, 0); err != nil {
		return nil, corrupt("the header cannot be read")
	}
	if string(header[:8]) != string(compoundMagic) {
		return nil, extract.Fail(extract.ReasonUnsupported, errors.New("the file is not an OLE2 compound file"))
	}

	shift := binary.LittleEndian.Uint16(header[0x1E:])
	if (shift != 9 && shift != 12) || binary.LittleEndian.Uint16(header[0x20:]) != 6 {
		return nil, corrupt("the sector sizes are not valid")
	}

	c := &compound{ctx: ctx, r: r, fileSize: size, sectorSize: 1 << shift}
	c.sectors = (size - c.sectorSize + c.sectorSize - 1) / c.sectorSize
	if c.sectors <= 0 {
		return nil, corrupt("the file holds no sectors")
	}
	c.miniCutoff = int64(binary.LittleEndian.Uint32(header[0x38:]))

	if err := c.loadFAT(header); err != nil {
		return nil, err
	}

	dir, err := c.chain(binary.LittleEndian.Uint32(header[0x30:]), -1)
	if err != nil {
		return nil, err
	}
	for i := 0; i+128 <= len(dir); i += 128 {
		c.entries = append(c.entries, c.parseEntry(dir[i:i+128]))
	}

	if first := binary.LittleEndian.Uint32(header[0x3C:]); first != endOfChain && binary.LittleEndian.Uint32(header[0x40:]) > 0 {
		raw, err := c.chain(first, -1)
		if err != nil {
			return nil, err
		}
		for i := 0; i+4 <= len(raw); i += 4 {
			c.miniFAT = append(c.miniFAT, binary.LittleEndian.Uint32(raw[i:]))
		}
	}

	return c, nil
}

func (c *compound) loadFAT(header []byte) error {
	count := int64(binary.LittleEndian.Uint32(header[0x2C:]))
	if count == 0 || count > c.sectors {
		return corrupt("the FAT size is not valid")
	}

	ids := make([]uint32, 0, count)
	for i := 0; i < 109 && int64(len(ids)) < count; i++ {
		ids = append(ids, binary.LittleEndian.Uint32(header[0x4C+4*i:]))
	}

	next := binary.LittleEndian.Uint32(header[0x44:])
	extra := int64(binary.LittleEndian.Uint32(header[0x48:]))
	for i := int64(0); int64(len(ids)) < count; i++ {
		if i >= extra {
			return corrupt("the FAT sector list is shorter than the FAT")
		}
		buf, err := c.sector(next)
		if err != nil {
			return err
		}
		for j := int64(0); j < c.sectorSize/4-1 && int64(len(ids)) < count; j++ {
			ids = append(ids, binary.LittleEndian.Uint32(buf[4*j:]))
		}
		next = binary.LittleEndian.Uint32(buf[c.sectorSize-4:])
	}

	for _, id := range ids {
		buf, err := c.sector(id)
		if err != nil {
			return err
		}
		for j := int64(0); j+4 <= c.sectorSize; j += 4 {
			c.fat = append(c.fat, binary.LittleEndian.Uint32(buf[j:]))
		}
	}

	return nil
}

func (c *compound) parseEntry(raw []byte) entry {
	units := int(binary.LittleEndian.Uint16(raw[0x40:]))/2 - 1
	if units < 0 || units > 31 {
		units = 0
	}
	name := make([]uint16, units)
	for i := range name {
		name[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}

	size := int64(binary.LittleEndian.Uint64(raw[0x78:]))
	if c.sectorSize == 512 {
		// The high half is undefined in the 512-byte-sector version.
		size = int64(binary.LittleEndian.Uint32(raw[0x78:]))
	}

	return entry{
		name:  string(utf16.Decode(name)),
		kind:  raw[0x42],
		left:  binary.LittleEndian.Uint32(raw[0x44:]),
		right: binary.LittleEndian.Uint32(raw[0x48:]),
		child: binary.LittleEndian.Uint32(raw[0x4C:]),
		start: binary.LittleEndian.Uint32(raw[0x74:]),
		size:  size,
	}
}

// sector reads one sector. The header is sector -1, so sector n starts after n+1 sectors.
func (c *compound) sector(id uint32) ([]byte, error) {
	if int64(id) >= c.sectors {
		return nil, corrupt("a sector number is outside the file")
	}

	buf := make([]byte, c.sectorSize)
	if n, err := c.r.ReadAt(buf, (int64(id)+1)*c.sectorSize); n < len(buf) {
		if err == nil || errors.Is(err, io.EOF) {
			return nil, corrupt("the file ends inside a sector")
		}

		return nil, err
	}

	return buf, nil
}

// chain follows a sector chain through the FAT. A negative want reads the whole chain.
func (c *compound) chain(start uint32, want int64) ([]byte, error) {
	var out []byte
	id := start
	for steps := int64(0); id != endOfChain; steps++ {
		if want >= 0 && int64(len(out)) >= want {
			break
		}
		if steps > c.sectors {
			return nil, corrupt("a sector chain loops")
		}
		if steps%1024 == 0 {
			if err := c.ctx.Err(); err != nil {
				return nil, err
			}
		}

		buf, err := c.sector(id)
		if err != nil {
			return nil, err
		}
		out = append(out, buf...)
		if int64(id) >= int64(len(c.fat)) {
			return nil, corrupt("a sector is missing from the FAT")
		}
		id = c.fat[id]
	}

	if want >= 0 {
		if int64(len(out)) < want {
			return nil, corrupt("a stream is shorter than its size says")
		}
		out = out[:want]
	}

	return out, nil
}

func (c *compound) readMini(start uint32, want int64) ([]byte, error) {
	if !c.miniLoaded {
		for _, e := range c.entries {
			if e.kind == typeRoot {
				if e.size < 0 || e.size > c.fileSize {
					return nil, corrupt("the mini stream size is not valid")
				}
				data, err := c.chain(e.start, e.size)
				if err != nil {
					return nil, err
				}
				c.mini = data

				break
			}
		}
		c.miniLoaded = true
	}

	out := make([]byte, 0, want)
	id := start
	for int64(len(out)) < want {
		if int64(id) >= int64(len(c.miniFAT)) || (int64(id)+1)*miniSector > int64(len(c.mini)) {
			return nil, corrupt("a mini sector is outside the mini stream")
		}
		out = append(out, c.mini[int64(id)*miniSector:(int64(id)+1)*miniSector]...)
		id = c.miniFAT[id]
		if int64(len(out)) < want && id == endOfChain {
			return nil, corrupt("a mini stream chain ends early")
		}
		if int64(len(out)) > c.fileSize+miniSector {
			return nil, corrupt("a mini stream chain loops")
		}
	}

	return out[:want], nil
}

// stream returns the content of the stream with that name in the root storage, or nil when
// there is none. Streams of embedded storages with the same name are not the document's.
func (c *compound) stream(name string) ([]byte, error) {
	index := c.find(name)
	if index < 0 {
		return nil, nil
	}

	e := c.entries[index]
	if e.size < 0 || e.size > c.fileSize {
		return nil, corrupt("a stream is larger than the file")
	}
	if e.size == 0 {
		return []byte{}, nil
	}
	if e.size < c.miniCutoff {
		return c.readMini(e.start, e.size)
	}

	return c.chain(e.start, e.size)
}

// find walks the tree of the entries directly under the root, and returns the index of the
// stream called name or -1. The walk visits each entry at most once, whatever the tree says.
func (c *compound) find(name string) int {
	if len(c.entries) == 0 || c.entries[0].kind != typeRoot {
		return -1
	}

	seen := make([]bool, len(c.entries))
	stack := []uint32{c.entries[0].child}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if int64(id) >= int64(len(c.entries)) || seen[id] {
			continue
		}

		seen[id] = true
		e := c.entries[id]
		if e.kind == typeStream && strings.EqualFold(e.name, name) {
			return int(id)
		}
		stack = append(stack, e.left, e.right)
	}

	return -1
}
