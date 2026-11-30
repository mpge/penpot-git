package gitsync

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mpge/penpot-git/lock"
	"github.com/mpge/penpot-git/penpot"
)

const (
	idA = "aaaaaaaa-0000-0000-0000-000000000001"
	idB = "bbbbbbbb-0000-0000-0000-000000000002"
)

type fakeSource struct {
	t     *testing.T
	files []penpot.File
	data  map[string]map[string]string
	fail  string
}

func (f *fakeSource) Files(context.Context) ([]penpot.File, error) { return f.files, nil }

func (f *fakeSource) Export(_ context.Context, id string, dst *os.File) error {
	if id == f.fail {
		return errors.New("export failed")
	}
	return writeZip(dst, f.data[id])
}

func writeZip(dst *os.File, entries map[string]string) error {
	zw := zip.NewWriter(dst)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err := w.Write([]byte(body)); err != nil {
			return err
		}
	}
	return zw.Close()
}

func source(t *testing.T) *fakeSource {
	return &fakeSource{
		t: t,
		files: []penpot.File{
			{ID: idA, Name: "Home / page!", Project: "Site", Team: "My Team"},
			{ID: idB, Name: "Logo", Project: "Brand", Team: "My Team"},
		},
		data: map[string]map[string]string{
			idA: {"manifest.json": `{"version":1,"files":[]}`, "files/a.json": `{"z":1,"a":0.10}`, "objects/i.png": "\x89PNG\r\n"},
			idB: {"manifest.json": `{"version":1}`},
		},
	}
}

func bare(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "remote.git")
	if out, err := exec.Command("git", "init", "--bare", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return dir
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func syncer(t *testing.T, src Source, remote string) *Syncer {
	t.Helper()
	s, err := New(src, Options{Remote: remote, Dir: filepath.Join(t.TempDir(), "repository")})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSyncCommitsAndPushes(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	res, err := s.Sync(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || !res.Pushed || res.Files != 2 {
		t.Fatalf("got %+v", res)
	}
	home := "designs/my-team/site/home-page--" + idA + "/"
	tree := gitOut(t, remote, "ls-tree", "-r", "--name-only", "main")
	for _, want := range []string{home + "manifest.json", home + "objects/i.png", "designs/penpot-git.json"} {
		if !strings.Contains(tree, want) {
			t.Errorf("missing %s in\n%s", want, tree)
		}
	}
	if got := gitOut(t, remote, "show", "main:"+home+"files/a.json"); got != "{\n  \"a\": 0.10,\n  \"z\": 1\n}" {
		t.Errorf("JSON was not formatted as expected: %s", got)
	}
	if got := gitOut(t, remote, "cat-file", "-s", "main:"+home+"objects/i.png"); got != "6" {
		t.Errorf("binary changed size: %s", got)
	}

	res, err = s.Sync(ctx, "")
	if err != nil || res.Changed || res.Pushed {
		t.Fatalf("second run: %+v, %v", res, err)
	}

	src.files = src.files[:1]
	if _, err = s.Sync(ctx, "Remove the logo"); err != nil {
		t.Fatal(err)
	}
	if tree = gitOut(t, remote, "ls-tree", "-r", "--name-only", "main"); strings.Contains(tree, idB) {
		t.Error("a deleted design is still in the tree")
	}
	if got := gitOut(t, remote, "log", "-1", "--format=%s", "main"); got != "Remove the logo" {
		t.Errorf("message: %q", got)
	}
	log, err := s.Log(ctx, 10)
	if err != nil || len(log) != 2 || log[0].Subject != "Remove the logo" || log[0].Time.IsZero() {
		t.Fatalf("log: %+v, %v", log, err)
	}
}

func TestFailedExportKeepsTheLastVersion(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	src.fail = idB
	src.data[idA]["files/new.json"] = `{}`
	res, err := s.Sync(ctx, "")
	if err == nil || !strings.Contains(err.Error(), "1 of 2 designs") || !res.Pushed {
		t.Fatalf("%+v %v", res, err)
	}
	tree := gitOut(t, remote, "ls-tree", "-r", "--name-only", "main")
	if !strings.Contains(tree, "files/new.json") || !strings.Contains(tree, "logo--"+idB+"/manifest.json") {
		t.Errorf("tree:\n%s", tree)
	}
}

func TestNothingIsCommittedWhenEveryExportFails(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	before := gitOut(t, remote, "rev-parse", "main")
	src.files, src.fail = src.files[:1], idA
	if _, err := s.Sync(ctx, ""); err == nil {
		t.Fatal("expected an error")
	}
	if gitOut(t, remote, "rev-parse", "main") != before {
		t.Error("something was pushed")
	}
}

// push commits files to the remote as another person would.
func push(t *testing.T, remote, path string, change func(clone string)) {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "clone")
	gitOut(t, ".", "clone", "-q", remote, clone)
	change(clone)
	gitOut(t, clone, "add", "-A", "--", path)
	gitOut(t, clone, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-qm", "Change")
	gitOut(t, clone, "push", "-q", "origin", "HEAD:main")
}

func TestAttributesCannotChangeDesigns(t *testing.T) {
	for _, rule := range []string{"* text\n", "*.json working-tree-encoding=UTF-16\n", "* filter=x ident\n"} {
		ctx, src, remote := context.Background(), source(t), bare(t)
		src.data[idA]["objects/i.png"] = "\x89PNG\r\n\x1a\r\nAAAA\r\n"
		s := syncer(t, src, remote)
		if _, err := s.Sync(ctx, ""); err != nil {
			t.Fatal(err)
		}
		push(t, remote, ".gitattributes", func(clone string) {
			os.WriteFile(filepath.Join(clone, ".gitattributes"), []byte(rule), 0o600)
		})
		src.data[idA]["objects/j.png"] = src.data[idA]["objects/i.png"]
		if _, err := s.Sync(ctx, ""); err != nil {
			t.Fatalf("%q: %v", rule, err)
		}
		out, err := exec.Command("git", "-C", remote, "cat-file", "blob", "main:designs/my-team/site/home-page--"+idA+"/objects/j.png").Output()
		if err != nil || string(out) != src.data[idA]["objects/j.png"] {
			t.Errorf("%q: stored %q, %v", rule, out, err)
		}
	}
}

func TestRecoversWhenDesignsIsReplacedByAFile(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	push(t, remote, "designs", func(clone string) {
		os.RemoveAll(filepath.Join(clone, "designs"))
		os.WriteFile(filepath.Join(clone, "designs"), []byte("x"), 0o600)
	})
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if tree := gitOut(t, remote, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(tree, idB) {
		t.Errorf("tree:\n%s", tree)
	}
}

func TestStaysInItsOwnRepository(t *testing.T) {
	outer := t.TempDir()
	gitOut(t, outer, "init", "-q")
	mine := filepath.Join(outer, "mine.txt")
	os.WriteFile(mine, []byte("uncommitted"), 0o600)
	dir := filepath.Join(outer, "data", "repository")
	os.MkdirAll(filepath.Join(dir, ".git"), 0o700) // Not a real repository.
	s, err := New(source(t), Options{Remote: bare(t), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(context.Background(), ""); err == nil {
		t.Error("expected an error")
	}
	if body, _ := os.ReadFile(mine); string(body) != "uncommitted" || gitOut(t, outer, "remote") != "" {
		t.Error("the outer repository changed")
	}
}

func TestRecoversFromAKilledRun(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(s.opts.Dir, ".git", "index.lock"), nil, 0o600)
	left := filepath.Join(filepath.Dir(s.opts.Dir), stalePrefix+"old")
	os.MkdirAll(left, 0o700)
	src.data[idB]["files/extra.json"] = `{}`
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("leftovers were kept")
	}
}

type slowSource struct {
	*fakeSource
	started, release chan struct{}
}

func (s slowSource) Files(ctx context.Context) ([]penpot.File, error) {
	close(s.started)
	<-s.release
	return s.fakeSource.Files(ctx)
}

func TestOnlyOneRunPerFolder(t *testing.T) {
	src := slowSource{source(t), make(chan struct{}), make(chan struct{})}
	s := syncer(t, src, "")
	done := make(chan error)
	go func() { _, err := s.Sync(context.Background(), ""); done <- err }()
	<-src.started
	other, _ := New(source(t), s.opts)
	if _, err := other.Sync(context.Background(), ""); !errors.Is(err, lock.ErrBusy) {
		t.Errorf("got %v", err)
	}
	close(src.release)
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestTokenOnlyGoesToTheRemote(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte("secret\n"), 0o600)
	remote := "https://git.example.com/x.git"
	if got, err := answer("Password for 'https://user@git.example.com': ", remote, "user", file); err != nil || got != "secret" {
		t.Errorf("%q %v", got, err)
	}
	if got, err := answer("Username for 'https://git.example.com': ", remote, "user", file); err != nil || got != "user" {
		t.Errorf("%q %v", got, err)
	}
	for _, q := range []string{
		"Password for 'https://user@evil.example.com': ", "Password for 'http://user@git.example.com': ",
		"Password for 'https://user@git.example.com:444': ", "Password for 'https://git.example.com@evil.example': ",
		"Enter passphrase for key '/k': ", "",
	} {
		if got, err := answer(q, remote, "user", file); err == nil {
			t.Errorf("%q was answered with %q", q, got)
		}
	}
}

func TestHostileJSON(t *testing.T) {
	for name, body := range map[string]string{
		"deep":   strings.Repeat("[", 9000) + strings.Repeat("]", 9000),
		"many":   "[" + strings.Repeat("{},", 2_000_000) + "{}]",
		"indent": "[" + strings.Repeat(strings.Repeat("[", 190)+strings.Repeat("]", 190)+",", 5000) + "1]",
	} {
		if _, err := formatJSON([]byte(body)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := formatJSON([]byte(`{"a":"[[[[{{{{,,,\\\"","b":[1,{"c":null}]}`)); err != nil {
		t.Error(err)
	}
}

func TestManyEntriesAreRefusedBeforeOpening(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "x.penpot")
	f, _ := os.Create(archive)
	zw := zip.NewWriter(f)
	for i := range 800_000 {
		zw.Create("files/" + strings.Repeat("a", 40) + strconv.Itoa(i))
	}
	zw.Close()
	f.Close()
	if err := checkDirectory(archive); err == nil {
		t.Error("accepted")
	}
}

func TestEmptyListDoesNotErase(t *testing.T) {
	src, remote := source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	src.files = nil
	if _, err := s.Sync(context.Background(), ""); err == nil {
		t.Fatal("expected an error")
	}
}

func TestKeepsOtherPeoplesCommits(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(t.TempDir(), "clone")
	gitOut(t, ".", "clone", "-q", remote, clone)
	if err := os.WriteFile(filepath.Join(clone, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, clone, "add", ".")
	gitOut(t, clone, "-c", "user.name=a", "-c", "user.email=a@b", "commit", "-qm", "Add a README")
	gitOut(t, clone, "push", "-q")

	src.data[idB]["files/extra.json"] = `{}`
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	tree := gitOut(t, remote, "ls-tree", "-r", "--name-only", "main")
	if !strings.Contains(tree, "README.md") || !strings.Contains(tree, "extra.json") {
		t.Errorf("lost something:\n%s", tree)
	}
}

func TestPushesCommitsLeftByAFailedPush(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(remote, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	src.data[idB]["files/extra.json"] = `{}`
	if _, err := s.Sync(ctx, ""); err == nil {
		t.Fatal("expected the push to fail")
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	res, err := s.Sync(ctx, "")
	if err != nil || !res.Pushed {
		t.Fatalf("got %+v, %v", res, err)
	}
	if tree := gitOut(t, remote, "ls-tree", "-r", "--name-only", "main"); !strings.Contains(tree, "extra.json") {
		t.Error("the earlier commit never reached the remote")
	}
}

func TestUnpackRefusesUnsafeEntries(t *testing.T) {
	for _, name := range []string{"../evil.json", "/abs.json", "a/../../b.json", `a\b.json`, "C:/x.json", ".git/config", "x/.GIT/hooks/a", "git~1/config", ".git./x", "files/.gitattributes", "files/.gitmodules", "HEAD", "config", "refs/heads/x", "files/a\x01b.json", "other/x.json"} {
		t.Run(name, func(t *testing.T) {
			archive := filepath.Join(t.TempDir(), "x.penpot")
			f, err := os.Create(archive)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeZip(f, map[string]string{"manifest.json": "{}", name: "{}"}); err != nil {
				t.Fatal(err)
			}
			f.Close()
			if _, err := Unpack(archive, filepath.Join(t.TempDir(), "out"), 1<<20); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestUnpackLimits(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "x.penpot")
	f, _ := os.Create(archive)
	if err := writeZip(f, map[string]string{"manifest.json": "{}", "objects/a.bin": strings.Repeat("a", 5000)}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := Unpack(archive, filepath.Join(t.TempDir(), "out"), 1000); err == nil {
		t.Fatal("accepted an archive over the limit")
	}
}

func TestPackRoundTrip(t *testing.T) {
	src := source(t)
	archive := filepath.Join(t.TempDir(), "a.penpot")
	f, _ := os.Create(archive)
	if err := src.Export(context.Background(), idA, f); err != nil {
		t.Fatal(err)
	}
	f.Close()
	dir, again, dir2 := filepath.Join(t.TempDir(), "d"), filepath.Join(t.TempDir(), "b.penpot"), filepath.Join(t.TempDir(), "d2")
	if _, err := Unpack(archive, dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := Pack(dir, again); err != nil {
		t.Fatal(err)
	}
	if _, err := Unpack(again, dir2, 1<<20); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"manifest.json", "files/a.json", "objects/i.png"} {
		a, _ := os.ReadFile(filepath.Join(dir, name))
		b, _ := os.ReadFile(filepath.Join(dir2, name))
		if len(a) == 0 || string(a) != string(b) {
			t.Errorf("%s differs", name)
		}
	}
	if Pack(dir, again) == nil {
		t.Error("overwrote an existing file")
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"Home / page!": "home-page", "../..": "untitled", "": "untitled", "AUX": "aux-file", "com1": "com1-file", "Éclair 2": "éclair-2"} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewRejectsUnsafeRemotes(t *testing.T) {
	for _, o := range []Options{{Dir: "d", Remote: "--upload-pack=x"}, {Dir: "d", Remote: "ext::sh -c id"}, {Dir: "d", Branch: "-x"}, {}} {
		if _, err := New(source(t), o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
}
