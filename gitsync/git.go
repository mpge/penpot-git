package gitsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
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
	dir    string
	remote string
	auth   GitAuth
}

// env keeps Git away from the caller's own configuration and prompts. The
// token stays in its file, so it is never in a URL or a process argument.
func (r *repo) env() ([]string, error) {
	env := []string{
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_ATTR_NOSYSTEM=1",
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
		env = append(env, "GIT_ASKPASS="+self, "PENPOT_GIT_ASKPASS=1", "PENPOT_GIT_ASKPASS_REMOTE="+r.remote,
			"PENPOT_GIT_ASKPASS_USER="+user, "PENPOT_GIT_ASKPASS_FILE="+r.auth.TokenFile)
	}
	ssh := []string{"ssh", "-F", "none", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "ConnectTimeout=30", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4"}
	if r.auth.KnownHosts != "" {
		ssh = append(ssh, "-o", quote(`UserKnownHostsFile="`+filepath.ToSlash(r.auth.KnownHosts)+`"`), "-o", "GlobalKnownHostsFile=none")
	}
	if r.auth.KeyFile != "" {
		ssh = append(ssh, "-o", "IdentitiesOnly=yes", "-i", quote(filepath.ToSlash(r.auth.KeyFile)))
	}
	return append(env, "GIT_SSH_COMMAND="+strings.Join(ssh, " ")), nil
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var prompt = regexp.MustCompile(`^(Username|Password) for '(https://[^']+)': ?$`)

// answer returns the credential Git asked for, but only for the remote's own
// host. Git asks for other hosts when a server redirects it.
func answer(question, remote, user, tokenFile string) (string, error) {
	m := prompt.FindStringSubmatch(question)
	if m == nil {
		return "", errors.New("unexpected credential prompt")
	}
	asked, err := url.Parse(m[2])
	if err != nil {
		return "", errors.New("unexpected credential prompt")
	}
	want, err := url.Parse(remote)
	if err != nil || want.Scheme != "https" || asked.Scheme != "https" || !strings.EqualFold(asked.Host, want.Host) {
		return "", fmt.Errorf("refused to send the Git token to %q", asked.Host)
	}
	if m[1] == "Username" {
		return user, nil
	}
	raw, err := os.ReadFile(tokenFile)
	if err != nil {
		return "", errors.New("cannot read the Git token file")
	}
	return strings.TrimSpace(string(raw)), nil
}

// Askpass answers Git's credential prompts when Git runs this program as its
// askpass helper. It reports whether it handled the call.
func Askpass() bool {
	if os.Getenv("PENPOT_GIT_ASKPASS") != "1" || len(os.Args) != 2 {
		return false
	}
	reply, err := answer(os.Args[1], os.Getenv("PENPOT_GIT_ASKPASS_REMOTE"), os.Getenv("PENPOT_GIT_ASKPASS_USER"), os.Getenv("PENPOT_GIT_ASKPASS_FILE"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(reply)
	return true
}

// capped keeps the first bytes of a command's output.
type capped struct {
	bytes.Buffer
	limit int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (r *repo) output(ctx context.Context, args ...string) (string, error) {
	env, err := r.env()
	if err != nil {
		return "", err
	}
	full := []string{
		"-c", "core.hooksPath=" + os.DevNull, "-c", "core.autocrlf=false", "-c", "core.longpaths=true",
		"-c", "core.fsmonitor=false", "-c", "core.attributesFile=" + os.DevNull, "-c", "core.symlinks=false",
		"-c", "credential.helper=", "-c", "commit.gpgSign=false", "-c", "gc.auto=0", "-c", "core.quotePath=false",
		"-c", "http.followRedirects=false", "-c", "http.lowSpeedLimit=1000", "-c", "http.lowSpeedTime=60",
		"-c", "fetch.recurseSubmodules=false", "-c", "submodule.recurse=false",
	}
	if args[0] != "init" {
		// Named explicitly, so Git never looks for a repository further up.
		full = append(full, "--git-dir="+filepath.Join(r.dir, ".git"), "--work-tree="+r.dir)
	}
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Dir = r.dir
	cmd.Env = env
	cmd.Cancel = func() error { return interrupt(cmd.Process) }
	cmd.WaitDelay = 10 * time.Second
	stdout, stderr := &capped{limit: 4 << 20}, &capped{limit: 4 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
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

// attributes outranks any .gitattributes in the repository, so designs are
// stored exactly as exported.
const attributes = designs + "/** -text -eol -ident -filter -working-tree-encoding\n"

// open prepares the working copy and brings it up to date with the remote.
func (s *Syncer) open(ctx context.Context) (*repo, error) {
	g := &repo{dir: s.opts.Dir, remote: s.opts.Remote, auth: s.opts.Git}
	if err := os.MkdirAll(s.opts.Dir, 0o700); err != nil {
		return nil, err
	}
	gitDir := filepath.Join(s.opts.Dir, ".git")
	if _, err := os.Lstat(gitDir); errors.Is(err, os.ErrNotExist) {
		if err := g.run(ctx, "init", "--quiet", "--initial-branch", s.opts.Branch); err != nil {
			return nil, err
		}
	}
	// A run that was killed leaves this behind. The folder is locked by now.
	if err := os.Remove(filepath.Join(gitDir, "index.lock")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(gitDir, "info"), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(gitDir, "info", "attributes"), []byte(attributes), 0o600); err != nil {
		return nil, err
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
	upstream := "refs/remotes/origin/" + s.opts.Branch
	if err := g.run(ctx, "fetch", "--quiet", "--prune", "--no-tags", "origin"); err != nil {
		return nil, err
	}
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

// staged reports whether the index differs from the last commit.
func (r *repo) staged(ctx context.Context) (bool, error) {
	if r.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD") != nil {
		return true, nil
	}
	tree, err := r.output(ctx, "write-tree")
	if err != nil {
		return false, err
	}
	head, err := r.output(ctx, "rev-parse", "HEAD^{tree}")
	return tree != head, err
}

func (r *repo) commit(ctx context.Context, o Options, message string) error {
	return r.run(ctx, "-c", "user.name="+o.Author, "-c", "user.email="+o.Email,
		"commit", "--quiet", "--no-verify", "--cleanup=whitespace", "--message", message)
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
