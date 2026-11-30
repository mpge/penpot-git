package gitsync

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Limits on what one archive may contain. Design files are far below them;
// they stop a hostile file from using up memory or disk.
const (
	maxEntries   = 500_000
	maxDirectory = 64 << 20
	maxJSON      = 32 << 20
	maxFormatted = 64 << 20
	maxDepth     = 200
	maxValues    = 1_000_000
)

// Unpack extracts a .penpot archive into dir and formats its JSON so that
// Git shows readable changes. It returns the number of bytes written.
func Unpack(archive, dir string, limit int64) (int64, error) {
	if err := checkDirectory(archive); err != nil {
		return 0, err
	}
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return 0, fmt.Errorf("not a .penpot archive: %w", err)
	}
	defer zr.Close()
	if len(zr.File) > maxEntries {
		return 0, errors.New("archive has too many entries")
	}
	var hasManifest bool
	var written int64
	for _, entry := range zr.File {
		name := entry.Name
		if strings.HasSuffix(name, "/") {
			continue
		}
		if !allowedName(name) || !entry.Mode().IsRegular() {
			return written, fmt.Errorf("archive entry %q is not allowed", name)
		}
		hasManifest = hasManifest || name == "manifest.json"
		n, err := extract(entry, filepath.Join(dir, filepath.FromSlash(name)), limit-written)
		written += n
		if err != nil {
			return written, fmt.Errorf("%q: %w", name, err)
		}
	}
	if !hasManifest {
		return written, errors.New("archive has no manifest.json")
	}
	return written, nil
}

// checkDirectory limits the size of the list of entries, which is read into
// memory all at once when an archive is opened.
func checkDirectory(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	bad := errors.New("not a .penpot archive")
	tail := make([]byte, min(info.Size(), 66_000))
	start := info.Size() - int64(len(tail))
	if _, err := f.ReadAt(tail, start); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	at := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if at < 0 || at+22 > len(tail) {
		return bad
	}
	size := uint64(binary.LittleEndian.Uint32(tail[at+12:]))
	count := binary.LittleEndian.Uint16(tail[at+10:])
	offset := binary.LittleEndian.Uint32(tail[at+16:])
	if count == 0xffff || size == 0xffffffff || offset == 0xffffffff {
		// The real values are in the zip64 record, which a locator points to.
		if at >= 20 && bytes.HasPrefix(tail[at-20:], []byte("PK\x06\x07")) {
			record := make([]byte, 56)
			pos := binary.LittleEndian.Uint64(tail[at-12:])
			if pos > uint64(info.Size()) {
				return bad
			}
			if _, err := f.ReadAt(record, int64(pos)); err != nil || !bytes.HasPrefix(record, []byte("PK\x06\x06")) {
				return bad
			}
			size = binary.LittleEndian.Uint64(record[40:])
		}
	}
	if size > maxDirectory {
		return errors.New("archive has too many entries")
	}
	return nil
}

// allowedName accepts only the paths Penpot writes. Nothing it accepts can
// leave the folder or be taken for a Git repository or Git settings.
func allowedName(name string) bool {
	if strings.ContainsAny(name, "\\:") || !fs.ValidPath(name) || path.Clean(name) != name {
		return false
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		if strings.HasPrefix(part, ".git") || strings.HasPrefix(part, "git~") {
			return false
		}
	}
	return name == "manifest.json" || strings.HasPrefix(name, "files/") || strings.HasPrefix(name, "objects/")
}

func extract(entry *zip.File, target string, limit int64) (int64, error) {
	src, err := entry.Open()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return 0, err
	}
	if strings.HasSuffix(entry.Name, ".json") {
		raw, err := io.ReadAll(io.LimitReader(src, maxJSON+1))
		if err != nil {
			return 0, err
		}
		if len(raw) > maxJSON {
			return 0, errors.New("entry is too large")
		}
		formatted, err := formatJSON(raw)
		if err != nil {
			return 0, err
		}
		if int64(len(formatted)) > limit {
			return 0, errors.New("archive is too large")
		}
		return int64(len(formatted)), writeNew(target, bytes.NewReader(formatted))
	}
	limited := &io.LimitedReader{R: src, N: limit + 1}
	if err := writeNew(target, limited); err != nil {
		return 0, err
	}
	n := limit + 1 - limited.N
	if n > limit {
		return n, errors.New("archive is too large")
	}
	return n, nil
}

func writeNew(target string, src io.Reader) error {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	return errors.Join(err, out.Close())
}

// checkJSON measures nesting and the number of values without decoding them.
func checkJSON(raw []byte) error {
	depth, values, inString := 0, 1, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case inString:
			if c == '\\' {
				i++
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
		case c == '{' || c == '[':
			depth++
			values++
		case c == '}' || c == ']':
			depth--
		case c == ',':
			values++
		}
		if depth > maxDepth {
			return errors.New("JSON is nested too deeply")
		}
		if values > maxValues {
			return errors.New("JSON has too many values")
		}
	}
	return nil
}

// limitedBuffer fails instead of growing past its limit.
type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, errors.New("formatted JSON is too large")
	}
	return b.Buffer.Write(p)
}

// formatJSON sorts keys and indents, keeping numbers exactly as written.
func formatJSON(raw []byte) ([]byte, error) {
	if err := checkJSON(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid JSON: extra data")
	}
	if indentedSize(value, 0) > maxFormatted {
		return nil, errors.New("formatted JSON is too large")
	}
	out := &limitedBuffer{limit: maxFormatted}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// indentedSize estimates the indentation alone, which nesting can multiply.
func indentedSize(value any, depth int) int {
	total := 2*depth + 1
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			total += indentedSize(item, depth+1)
		}
		total += 2*depth + 1
	case []any:
		for _, item := range v {
			total += indentedSize(item, depth+1)
		}
		total += 2*depth + 1
	}
	return total
}

// Pack rebuilds a .penpot archive from an unpacked folder, for importing.
func Pack(dir, archive string) (err error) {
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		return fmt.Errorf("%s is not an unpacked Penpot file: no manifest.json", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var names []string
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() || !allowedName(p) {
			return fmt.Errorf("%q does not belong in a Penpot file", p)
		}
		names = append(names, p)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(names)
	out, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(archive)
		}
	}()
	zw := zip.NewWriter(out)
	for _, name := range names {
		if err := addFile(zw, root, name); err != nil {
			return err
		}
	}
	return zw.Close()
}

func addFile(zw *zip.Writer, root *os.Root, name string) error {
	src, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return err
	}
	defer src.Close()
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, src)
	return err
}
