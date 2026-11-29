// Package office reads the document formats that are zip files of XML parts: Word, Excel and
// PowerPoint (Office Open XML) and OpenDocument text. It never writes to disk and never
// follows a reference outside the archive, and every read is bounded so that a hostile file
// ends in an error and not in an exhausted machine.
package office

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf16"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// MaxSize is the largest Office, OpenDocument or RTF file read.
const MaxSize = 50 << 20

// limits bound what an archive may expand to. They are variables so tests can lower them.
var limits = struct {
	// entries is the most files an archive may hold.
	entries int
	// entry is the most bytes one file may expand to.
	entry int64
	// total is the most bytes all the files read from one archive may expand to.
	total int64
	// ratio is the highest ratio of expanded to compressed size, for entries larger than
	// ratioFloor. Text compresses well, but not a thousand to one.
	ratio int64
	// ratioFloor keeps small entries, whose ratio means little, out of the ratio check.
	ratioFloor int64
}{entries: 10000, entry: 64 << 20, total: 256 << 20, ratio: 1000, ratioFloor: 1 << 20}

var (
	zipMagic = []byte("PK\x03\x04")
	oleMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

	// errMissingPart is returned for a part that is not in the archive.
	errMissingPart = errors.New("the archive has no such part")
)

// archive is an opened zip file with its limits applied.
type archive struct {
	files     map[string]*zip.File
	totalLeft int64
}

// openArchive checks that r is a zip file within the limits.
//
// An Office file that is not a zip file starts with the signature of a compound file. That
// is how Office stores a password-protected document, and also how the old binary formats
// look, so it is told apart by the stream a protected package carries.
func openArchive(r io.ReaderAt, size int64) (*archive, error) {
	head := make([]byte, len(oleMagic))
	n, _ := r.ReadAt(head, 0)
	head = head[:n]

	switch {
	case bytes.HasPrefix(head, oleMagic):
		if holdsText(r, size, "EncryptedPackage") {
			return nil, extract.Fail(extract.ReasonEncrypted, errors.New("the document is password protected"))
		}

		return nil, extract.Fail(extract.ReasonUnsupported, errors.New("this is an old binary Office file, not a zip package"))
	case !bytes.HasPrefix(head, zipMagic):
		return nil, extract.Fail(extract.ReasonCorrupt, errors.New("not a zip file"))
	}

	reader, err := zip.NewReader(r, size)
	if err != nil {
		return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("read the archive: %w", err))
	}
	if len(reader.File) > limits.entries {
		return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("the archive holds %d files, the limit is %d", len(reader.File), limits.entries))
	}

	files := make(map[string]*zip.File, len(reader.File))
	var declared int64
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		expanded := int64(file.UncompressedSize64)
		if file.UncompressedSize64 > uint64(limits.entry) {
			return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("%s expands to more than %d bytes", file.Name, limits.entry))
		}
		if expanded > limits.ratioFloor && file.CompressedSize64 > 0 && expanded/int64(file.CompressedSize64) > limits.ratio {
			return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("%s is compressed more than %d to one", file.Name, limits.ratio))
		}
		if declared += expanded; declared > limits.total {
			return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("the archive expands to more than %d bytes", limits.total))
		}
		files[file.Name] = file
	}

	return &archive{files: files, totalLeft: limits.total}, nil
}

// holdsText reports whether a file contains a string, as ASCII or as UTF-16 (compound files
// name their streams in UTF-16). It reads in blocks, so it needs no more memory than one.
func holdsText(r io.ReaderAt, size int64, text string) bool {
	ascii := []byte(text)
	units := utf16.Encode([]rune(text))
	wide := make([]byte, 0, 2*len(units))
	for _, unit := range units {
		wide = append(wide, byte(unit), byte(unit>>8))
	}

	const block = 1 << 20
	overlap := len(wide)
	buffer := make([]byte, block+overlap)
	var offset int64
	for offset < size {
		n, _ := r.ReadAt(buffer, offset)
		if n == 0 {
			return false
		}
		if bytes.Contains(buffer[:n], ascii) || bytes.Contains(buffer[:n], wide) {
			return true
		}
		if int64(n) >= size-offset {
			return false
		}
		offset += block
	}

	return false
}

// has reports whether the archive holds a part.
func (a *archive) has(name string) bool {
	_, ok := a.files[name]

	return ok
}

// open returns a part for reading. Reading is capped by the limits however much the part
// claims to hold.
func (a *archive) open(name string) (io.ReadCloser, error) {
	file, ok := a.files[name]
	if !ok {
		return nil, errMissingPart
	}
	if file.Flags&0x1 != 0 {
		return nil, extract.Fail(extract.ReasonEncrypted, fmt.Errorf("%s is encrypted", name))
	}

	reader, err := file.Open()
	if err != nil {
		return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("open %s: %w", name, err))
	}

	return &guardedReader{reader: reader, archive: a, entryLeft: limits.entry, name: name}, nil
}

// guardedReader fails when a part expands beyond the limits, which a zip file can do whatever
// its directory says.
type guardedReader struct {
	reader    io.ReadCloser
	archive   *archive
	entryLeft int64
	name      string
}

func (g *guardedReader) Read(p []byte) (int, error) {
	allowed := min(g.entryLeft, g.archive.totalLeft)
	if allowed <= 0 {
		// The limit is used up. A part that ends exactly here is fine; one that goes on is not.
		var probe [1]byte
		n, err := g.reader.Read(probe[:])
		if n > 0 {
			return 0, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("%s expands beyond the limit", g.name))
		}

		return 0, err
	}
	if int64(len(p)) > allowed {
		p = p[:allowed]
	}

	n, err := g.reader.Read(p)
	g.entryLeft -= int64(n)
	g.archive.totalLeft -= int64(n)

	return n, err
}

func (g *guardedReader) Close() error { return g.reader.Close() }

// relationship is one entry of a part's relationships file.
type relationship struct {
	ID     string
	Type   string
	Target string
}

// relsName is where the relationships of a part are kept: "word/document.xml" has them in
// "word/_rels/document.xml.rels", and the package itself in "_rels/.rels".
func relsName(part string) string {
	dir, base := path.Split(part)

	return dir + "_rels/" + base + ".rels"
}

// resolve turns the target of a relationship into the name of a part in the archive. A target
// is relative to the folder of the part that names it, or to the root when it starts with a
// slash. One that climbs out of the archive resolves to nothing.
func resolve(part string, target string) string {
	if target == "" || strings.Contains(target, "://") {
		return ""
	}

	var name string
	if strings.HasPrefix(target, "/") {
		name = path.Clean(target[1:])
	} else {
		name = path.Join(path.Dir(part), target)
		if part == "" {
			name = path.Clean(target)
		}
	}
	if name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return ""
	}

	return name
}
