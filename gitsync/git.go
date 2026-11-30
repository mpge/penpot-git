package gitsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// GitAuth says how to reach the remote. Use a token for HTTPS, or a key and a
// known_hosts file for SSH.
type GitAuth struct {
	Username   string
	TokenFile  string
	KeyFile    string
	KnownHosts string
}

type repo struct {
	dir  string
	auth GitAuth
}

// env keeps Git away from the caller's own configuration and prompts. The
// token stays in its file, so it is never in a URL or a process argument.
func (r *repo) env() ([]string, error) {
	env := []string{
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=https:ssh:file",
		"LC_ALL=C",
	}
	for _, key := range []string{"PATH", "HOME", "SystemRoot", "TEMP", "TMP", "TMPDIR", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	if r.auth.TokenFile != "" {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		user := r.auth.Username
		if user == "" {
			user = "x-access-token"
		}
		env = append(env, "GIT_ASKPASS="+self, "PENPOT_GIT_ASKPASS=1",
			"PENPOT_GIT_ASKPASS_USER="+user, "PENPOT_GIT_ASKPASS_FILE="+r.auth.TokenFile)
	}
	ssh := []string{"ssh", "-F", "none", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes"}
	if r.auth.KnownHosts != "" {
		ssh = append(ssh, "-o", "UserKnownHostsFile="+quote(r.auth.KnownHosts), "-o", "GlobalKnownHostsFile=none")
	}
	if r.auth.KeyFile != "" {
		ssh = append(ssh, "-o", "IdentitiesOnly=yes", "-i", quote(r.auth.KeyFile))
	}
	return append(env, "GIT_SSH_COMMAND="+strings.Join(ssh, " ")), nil
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(filepath.ToSlash(s), "'", `'\''`) + "'"
}

// Askpass answers Git's credential prompts when Git runs this program as its
// askpass helper. It reports whether it handled the call.
func Askpass() bool {
	if os.Getenv("PENPOT_GIT_ASKPASS") != "1" || len(os.Args) != 2 {
		return false
	}
	if strings.HasPrefix(strings.ToLower(os.Args[1]), "username") {
		fmt.Println(os.Getenv("PENPOT_GIT_ASKPASS_USER"))
		return true
	}
	raw, err := os.ReadFile(os.Getenv("PENPOT_GIT_ASKPASS_FILE"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the Git token file")
		os.Exit(1)
	}
	fmt.Println(strings.TrimSpace(string(raw)))
	return true
}

func (r *repo) output(ctx context.Context, args ...string) (string, error) {
	env, err := r.env()
	if err != nil {
		return "", err
	}
	full := append([]string{
		"-c", "core.hooksPath=" + os.DevNull, "-c", "core.autocrlf=false", "-c", "core.longpaths=true",
		"-c", "credential.helper=", "-c", "commit.gpgSign=false", "-c", "gc.auto=0", "-c", "core.quotePath=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = r.dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 500 {
			detail = detail[:500]
		}
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, detail)
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

func (r *repo) run(ctx context.Context, args ...string) error {
	_, err := r.output(ctx, args...)
	return err
}

// open prepares the working copy and brings it up to date with the remote.
func (s *Syncer) open(ctx context.Context) (*repo, error) {
	g := &repo{dir: s.opts.Dir, auth: s.opts.Git}
	if err := os.MkdirAll(s.opts.Dir, 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(s.opts.Dir, ".git")); errors.Is(err, os.ErrNotExist) {
		if err := g.run(ctx, "init", "--quiet", "--initial-branch", s.opts.Branch); err != nil {
			return nil, err
		}
	}
	if s.opts.Remote == "" {
		return g, nil
	}
	if err := g.run(ctx, "config", "remote.origin.url", s.opts.Remote); err != nil {
		return nil, err
	}
	if err := g.run(ctx, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return nil, err
	}
	if err := g.run(ctx, "fetch", "--quiet", "--prune", "origin"); err != nil {
		return nil, err
	}
	upstream := "refs/remotes/origin/" + s.opts.Branch
	if g.run(ctx, "rev-parse", "--verify", "--quiet", upstream) != nil {
		return g, nil
	}
	if g.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD") != nil {
		return g, g.run(ctx, "checkout", "--quiet", "--force", "-B", s.opts.Branch, upstream)
	}
	// Keep unpushed commits from a failed run when the remote has not moved. If
	// both moved, start from the remote: the designs are exported again anyway.
	if err := g.run(ctx, "reset", "--quiet", "--hard", "HEAD"); err != nil {
		return nil, err
	}
	if err := g.run(ctx, "merge", "--quiet", "--ff-only", upstream); err == nil {
		return g, nil
	}
	if err := g.run(ctx, "merge-base", "--is-ancestor", upstream, "HEAD"); err == nil {
		return g, nil
	}
	return g, g.run(ctx, "reset", "--quiet", "--hard", upstream)
}

func (r *repo) commit(ctx context.Context, o Options, message string) error {
	return r.run(ctx, "-c", "user.name="+o.Author, "-c", "user.email="+o.Email,
		"commit", "--quiet", "--no-verify", "--message", message, "--", designs)
}

// push sends new commits without ever forcing, and reports whether any were sent.
func (r *repo) push(ctx context.Context, branch string) (bool, error) {
	head, err := r.output(ctx, "rev-parse", "HEAD")
	if err != nil {
		return false, err
	}
	if up, err := r.output(ctx, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil && up == head {
		return false, nil
	}
	return true, r.run(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
}
