package gitsync

import (
	"archive/zip"
	"bytes"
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

const (
	maxEntries = 500_000
	maxJSON    = 256 << 20
)

// Unpack extracts a .penpot archive into dir and formats its JSON so that
// Git shows readable changes.
func Unpack(archive, dir string, maxTotal int64) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("not a .penpot archive: %w", err)
	}
	defer zr.Close()
	if len(zr.File) > maxEntries {
		return errors.New("archive has too many entries")
	}
	var hasManifest bool
	remaining := maxTotal
	for _, entry := range zr.File {
		name := entry.Name
		if strings.HasSuffix(name, "/") {
			continue
		}
		if !safeName(name) || !entry.Mode().IsRegular() {
			return fmt.Errorf("archive entry %q is not allowed", name)
		}
		hasManifest = hasManifest || name == "manifest.json"
		n, err := extract(entry, filepath.Join(dir, filepath.FromSlash(name)), remaining)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		remaining -= n
	}
	if !hasManifest {
		return errors.New("archive has no manifest.json")
	}
	return nil
}

// safeName reports whether an archive path stays inside its folder and cannot
// be mistaken for Git's own data on any operating system.
func safeName(name string) bool {
	if name == "" || strings.ContainsAny(name, "\\:\x00") || !fs.ValidPath(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(strings.TrimRight(part, " ."), ".git") || strings.HasPrefix(strings.ToLower(part), "git~") {
			return false
		}
	}
	return path.Clean(name) == name
}

func extract(entry *zip.File, target string, limit int64) (int64, error) {
	src, err := entry.Open()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	if strings.HasSuffix(entry.Name, ".json") {
		max := min(limit, int64(maxJSON))
		raw, err := io.ReadAll(io.LimitReader(src, max+1))
		if err != nil {
			return 0, err
		}
		if int64(len(raw)) > max {
			return 0, errors.New("entry is too large")
		}
		formatted, err := formatJSON(raw)
		if err != nil {
			return 0, err
		}
		return int64(len(raw)), os.WriteFile(target, formatted, 0o644)
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(src, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = errors.New("archive is too large")
	}
	return n, err
}

// formatJSON sorts keys and indents, keeping numbers exactly as written.
func formatJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid JSON: extra data")
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Pack rebuilds a .penpot archive from an unpacked folder, for importing.
func Pack(dir, archive string) (err error) {
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		return fmt.Errorf("%s is not an unpacked Penpot file: no manifest.json", dir)
	}
	var names []string
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		rel, err := filepath.Rel(dir, p)
		names = append(names, rel)
		return err
	})
	if err != nil {
		return err
	}
	sort.Strings(names)
	out, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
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
	for _, rel := range names {
		if err := addFile(zw, filepath.Join(dir, rel), filepath.ToSlash(rel)); err != nil {
			return err
		}
	}
	return zw.Close()
}

func addFile(zw *zip.Writer, source, name string) error {
	src, err := os.Open(source)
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
