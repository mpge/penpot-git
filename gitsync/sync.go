// Package gitsync keeps a Git repository in step with the files of a Penpot
// instance.
package gitsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/mpge/penpot-git/lock"
	"github.com/mpge/penpot-git/penpot"
)

const (
	designs     = "designs"
	indexName   = "penpot-git.json"
	stalePrefix = ".penpot-git-tmp-"
)

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// Source lists and exports Penpot files.
type Source interface {
	Files(ctx context.Context) ([]penpot.File, error)
	Export(ctx context.Context, fileID string, dst *os.File) error
}

// Options configures a Syncer.
type Options struct {
	Remote     string // Git URL to push to. Empty keeps commits local.
	Branch     string
	Dir        string // Working copy, kept between runs.
	Author     string
	Email      string
	Git        GitAuth
	MaxBytes   int64 // Largest unpacked design.
	MaxTotal   int64 // Largest run, unpacked.
	AllowEmpty bool  // Permit a run that would remove every design.
}

// Syncer copies Penpot files into Git.
type Syncer struct {
	src  Source
	opts Options
}

// Result describes a finished run.
type Result struct {
	Commit  string
	Files   int
	Changed bool
	Pushed  bool
}

func (r Result) String() string {
	files := fmt.Sprintf("%d files", r.Files)
	if r.Files == 1 {
		files = "1 file"
	}
	if !r.Changed {
		if r.Pushed {
			return files + ", no changes. Pushed earlier commits."
		}
		return files + ", no changes"
	}
	s := fmt.Sprintf("%s, commit %s", files, short(r.Commit))
	if r.Pushed {
		s += ", pushed"
	}
	return s
}

// New returns a Syncer.
func New(src Source, opts Options) (*Syncer, error) {
	if opts.Dir == "" {
		return nil, errors.New("a working directory is required")
	}
	if opts.Branch == "" {
		opts.Branch = "main"
	}
	if strings.HasPrefix(opts.Branch, "-") || strings.ContainsAny(opts.Branch, " ~^:?*[\\") {
		return nil, fmt.Errorf("invalid branch name %q", opts.Branch)
	}
	if strings.HasPrefix(opts.Remote, "-") || strings.Contains(opts.Remote, "ext::") {
		return nil, errors.New("invalid Git remote")
	}
	if opts.Author == "" {
		opts.Author = "penpot-git"
	}
	if opts.Email == "" {
		opts.Email = "penpot-git@localhost"
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 2 << 30
	}
	if opts.MaxTotal == 0 {
		opts.MaxTotal = 20 << 30
	}
	// Relative paths would otherwise be read from the working copy.
	for _, p := range []*string{&opts.Dir, &opts.Git.TokenFile, &opts.Git.KeyFile, &opts.Git.KnownHosts} {
		if *p == "" {
			continue
		}
		abs, err := filepath.Abs(*p)
		if err != nil {
			return nil, err
		}
		*p = abs
	}
	return &Syncer{src: src, opts: opts}, nil
}

type indexEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project"`
	Team    string `json:"team"`
	Path    string `json:"path"`
}

// Sync exports every file, commits the differences and pushes them. A design
// that cannot be exported keeps its last version, and the run returns an error
// after the others are saved.
func (s *Syncer) Sync(ctx context.Context, message string) (Result, error) {
	var res Result
	parent := filepath.Dir(s.opts.Dir)
	unlock, err := lock.Acquire(filepath.Join(parent, ".penpot-git"))
	if err != nil {
		return res, err
	}
	defer unlock()
	if err := removeStale(parent); err != nil {
		return res, err
	}
	g, err := s.open(ctx)
	if err != nil {
		return res, err
	}
	files, err := s.src.Files(ctx)
	if err != nil {
		return res, err
	}
	res.Files = len(files)
	target := filepath.Join(s.opts.Dir, designs)
	if len(files) == 0 && !s.opts.AllowEmpty {
		if entries, _ := os.ReadDir(target); len(entries) > 0 {
			return res, errors.New("no files were listed but the repository has some; stopping so they are not removed")
		}
	}

	staging, err := os.MkdirTemp(parent, stalePrefix)
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(staging)
	index, failed, err := s.exportAll(ctx, files, staging)
	if err != nil {
		return res, err
	}
	if err := writeIndex(filepath.Join(staging, designs), index); err != nil {
		return res, err
	}
	if err := os.RemoveAll(target); err != nil {
		return res, err
	}
	if err := os.Rename(filepath.Join(staging, designs), target); err != nil {
		return res, err
	}

	// Start from the last commit, so that only designs can be committed.
	if g.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD") == nil {
		if err := g.run(ctx, "read-tree", "HEAD"); err != nil {
			return res, err
		}
	}
	// Clears a file or link someone may have pushed in place of the folder.
	if err := g.run(ctx, "rm", "-r", "--cached", "--quiet", "--ignore-unmatch", "--", designs); err != nil {
		return res, err
	}
	if err := g.run(ctx, "add", "--all", "--force", "--", designs); err != nil {
		return res, err
	}
	changed, err := g.staged(ctx)
	if err != nil {
		return res, err
	}
	if changed {
		if err := g.commit(ctx, s.opts, commitMessage(message, len(files))); err != nil {
			return res, err
		}
		res.Changed = true
	}
	if head, err := g.output(ctx, "rev-parse", "--verify", "HEAD"); err == nil {
		res.Commit = head
	}
	if s.opts.Remote != "" && res.Commit != "" {
		pushed, err := g.push(ctx, s.opts.Branch)
		if err != nil {
			return res, errors.Join(err, failed)
		}
		res.Pushed = pushed
	}
	if failed != nil {
		return res, fmt.Errorf("%s, but %w", res, failed)
	}
	return res, nil
}

// removeStale deletes what a killed run left behind.
func removeStale(parent string) error {
	left, err := filepath.Glob(filepath.Join(parent, stalePrefix+"*"))
	for _, p := range left {
		err = errors.Join(err, os.RemoveAll(p))
	}
	return err
}

// exportAll returns the index, and separately which designs failed.
func (s *Syncer) exportAll(ctx context.Context, files []penpot.File, staging string) (index []indexEntry, failed, err error) {
	root := filepath.Join(staging, designs)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, nil, err
	}
	var failures []error
	remaining := s.opts.MaxTotal
	seen := map[string]bool{}
	for _, f := range files {
		if !uuid.MatchString(f.ID) {
			return nil, nil, fmt.Errorf("file %q has an unexpected id", f.Name)
		}
		if seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		rel := filepath.Join(slug(f.Team), slug(f.Project), slug(f.Name)+"--"+f.ID)
		dir := filepath.Join(root, rel)
		n, err := s.exportOne(ctx, f, filepath.Join(staging, "export.penpot"), dir, min(s.opts.MaxBytes, remaining))
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%q: %w", f.Name, err))
			kept, err := s.keepLast(f.ID, dir)
			if err != nil {
				return nil, nil, err
			}
			if !kept {
				continue
			}
			n = 0
		}
		remaining -= n
		index = append(index, indexEntry{f.ID, f.Name, f.Project, f.Team, filepath.ToSlash(rel)})
	}
	if len(failures) > 0 {
		if len(failures) == len(seen) {
			return nil, nil, fmt.Errorf("no design could be exported: %w", failures[0])
		}
		failed = fmt.Errorf("%d of %d designs could not be exported: %w", len(failures), len(seen), errors.Join(failures[:min(5, len(failures))]...))
	}
	sort.Slice(index, func(i, j int) bool { return index[i].Path < index[j].Path })
	return index, failed, nil
}

// keepLast moves the version already in the repository to dir, and reports
// whether there was one.
func (s *Syncer) keepLast(id, dir string) (bool, error) {
	if err := os.RemoveAll(dir); err != nil {
		return false, err
	}
	found, err := filepath.Glob(filepath.Join(s.opts.Dir, designs, "*", "*", "*--"+id))
	if err != nil {
		return false, err
	}
	for _, old := range found {
		if info, err := os.Lstat(old); err != nil || !info.IsDir() {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			return false, err
		}
		return true, os.CopyFS(dir, regularOnly{os.DirFS(old)})
	}
	return false, nil
}

// regularOnly refuses links and devices, which a design never has.
type regularOnly struct{ fs.FS }

func (r regularOnly) Open(name string) (fs.File, error) {
	info, err := fs.Lstat(r.FS, name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", name)
	}
	return r.FS.Open(name)
}

func (s *Syncer) exportOne(ctx context.Context, f penpot.File, archive, dir string, limit int64) (int64, error) {
	tmp, err := os.OpenFile(archive, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	err = s.src.Export(ctx, f.ID, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	return Unpack(archive, dir, limit)
}

func writeIndex(dir string, index []indexEntry) error {
	if index == nil {
		index = []indexEntry{}
	}
	raw, err := json.MarshalIndent(map[string]any{"files": index}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, indexName), append(raw, '\n'), 0o600)
}

var reserved = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³])$`)

// slug turns a name people typed into a folder name that is safe everywhere.
func slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 60 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "untitled"
	}
	if reserved.MatchString(out) {
		return out + "-file" // Windows cannot create a folder with this name.
	}
	return out
}

func commitMessage(message string, files int) string {
	message = strings.TrimSpace(message)
	if message != "" {
		if len(message) > 2000 {
			message = message[:2000]
		}
		return message
	}
	if files == 1 {
		return "Update 1 design"
	}
	return fmt.Sprintf("Update %d designs", files)
}

func short(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

// Commit is one entry of the design history.
type Commit struct {
	Hash    string
	Subject string
	Time    time.Time
}

// Log returns the latest commits that touched designs.
func (s *Syncer) Log(ctx context.Context, n int) ([]Commit, error) {
	if _, err := os.Stat(filepath.Join(s.opts.Dir, ".git")); err != nil {
		return nil, nil
	}
	g := &repo{dir: s.opts.Dir, remote: s.opts.Remote, auth: s.opts.Git}
	if _, err := g.output(ctx, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return nil, nil
	}
	out, err := g.output(ctx, "log", fmt.Sprintf("-%d", n), "--format=%H%x00%cI%x00%<(200,trunc)%s", "--", designs)
	if err != nil || out == "" {
		return nil, err
	}
	var commits []Commit
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\x00", 3)
		if len(parts) != 3 {
			continue
		}
		t, _ := time.Parse(time.RFC3339, parts[1])
		commits = append(commits, Commit{Hash: parts[0], Subject: strings.TrimSpace(parts[2]), Time: t})
	}
	return commits, nil
}
