// Package gitsync keeps a Git repository in step with the files of a Penpot
// instance.
package gitsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/mpge/penpot-git/penpot"
)

const (
	designs   = "designs"
	indexName = "penpot-git.json"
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
	MaxBytes   int64 // Largest unpacked file.
	AllowEmpty bool  // Permit a run that would remove every design.
}

// Syncer copies Penpot files into Git. It is not safe for concurrent use.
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
		opts.MaxBytes = 4 << 30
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

// Sync exports every file, commits the differences and pushes them. Nothing
// is committed unless every export succeeds.
func (s *Syncer) Sync(ctx context.Context, message string) (Result, error) {
	var res Result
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
			return res, errors.New("Penpot listed no files but the repository has some; stopping so they are not removed")
		}
	}

	staging, err := os.MkdirTemp(filepath.Dir(s.opts.Dir), ".penpot-git-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(staging)
	index, err := s.exportAll(ctx, files, staging)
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

	if err := g.run(ctx, "add", "--all", "--force", "--", designs); err != nil {
		return res, err
	}
	dirty, err := g.output(ctx, "status", "--porcelain", "--", designs)
	if err != nil {
		return res, err
	}
	if dirty != "" {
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
			return res, err
		}
		res.Pushed = pushed
	}
	return res, nil
}

func (s *Syncer) exportAll(ctx context.Context, files []penpot.File, staging string) ([]indexEntry, error) {
	root := filepath.Join(staging, designs)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	index := make([]indexEntry, 0, len(files))
	seen := map[string]bool{}
	for _, f := range files {
		if !uuid.MatchString(f.ID) {
			return nil, fmt.Errorf("file %q has an unexpected id", f.Name)
		}
		if seen[f.ID] {
			continue
		}
		seen[f.ID] = true
		rel := filepath.Join(slug(f.Team), slug(f.Project), slug(f.Name)+"--"+f.ID)
		if err := s.exportOne(ctx, f, filepath.Join(staging, "export.penpot"), filepath.Join(root, rel)); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		index = append(index, indexEntry{f.ID, f.Name, f.Project, f.Team, filepath.ToSlash(rel)})
	}
	sort.Slice(index, func(i, j int) bool { return index[i].Path < index[j].Path })
	return index, nil
}

func (s *Syncer) exportOne(ctx context.Context, f penpot.File, archive, dir string) error {
	tmp, err := os.Create(archive)
	if err != nil {
		return err
	}
	err = s.src.Export(ctx, f.ID, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return Unpack(archive, dir, s.opts.MaxBytes)
}

func writeIndex(dir string, index []indexEntry) error {
	raw, err := json.MarshalIndent(map[string]any{"files": index}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, indexName), append(raw, '\n'), 0o644)
}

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
	g := &repo{dir: s.opts.Dir, auth: s.opts.Git}
	if _, err := g.output(ctx, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return nil, nil
	}
	out, err := g.output(ctx, "log", fmt.Sprintf("-%d", n), "--format=%H%x00%cI%x00%s", "--", designs)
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
		commits = append(commits, Commit{Hash: parts[0], Subject: parts[2], Time: t})
	}
	return commits, nil
}
