package gitsync

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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

func TestFailedExportChangesNothing(t *testing.T) {
	ctx, src, remote := context.Background(), source(t), bare(t)
	s := syncer(t, src, remote)
	if _, err := s.Sync(ctx, ""); err != nil {
		t.Fatal(err)
	}
	before := gitOut(t, remote, "rev-parse", "main")
	src.fail = idB
	if _, err := s.Sync(ctx, ""); err == nil {
		t.Fatal("expected an error")
	}
	if gitOut(t, remote, "rev-parse", "main") != before || gitOut(t, s.opts.Dir, "status", "--porcelain") != "" {
		t.Error("a failed run left changes behind")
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

	src.data[idB]["extra.json"] = `{}`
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
	src.data[idB]["extra.json"] = `{}`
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
	for _, name := range []string{"../evil.json", "/abs.json", "a/../../b.json", `a\b.json`, "C:/x.json", ".git/config", "x/.GIT/hooks/a", "git~1/config", ".git./x"} {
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
			if err := Unpack(archive, filepath.Join(t.TempDir(), "out"), 1<<20); err == nil {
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
	if err := Unpack(archive, filepath.Join(t.TempDir(), "out"), 1000); err == nil {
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
	for _, err := range []error{Unpack(archive, dir, 1<<20), Pack(dir, again), Unpack(again, dir2, 1<<20)} {
		if err != nil {
			t.Fatal(err)
		}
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
	for in, want := range map[string]string{"Home / page!": "home-page", "../..": "untitled", "": "untitled", "Éclair 2": "éclair-2"} {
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
