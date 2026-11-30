package config

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/mpge/penpot-git/gitsync"
)

// Git reads the GIT_ settings.
func Git(dataDir string) (gitsync.Options, error) {
	remote := Get("GIT_REMOTE", "")
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return gitsync.Options{}, errors.New("GIT_REMOTE is not a valid address")
		}
		if u.User != nil {
			if _, has := u.User.Password(); has || u.Scheme == "https" {
				return gitsync.Options{}, errors.New("GIT_REMOTE must not contain credentials; use GIT_TOKEN_FILE")
			}
		}
	}
	if strings.HasPrefix(strings.ToLower(remote), "http://") {
		return gitsync.Options{}, errors.New("GIT_REMOTE must use https or ssh")
	}
	return gitsync.Options{
		Remote: remote,
		Branch: Get("GIT_BRANCH", "main"),
		Dir:    filepath.Join(dataDir, "repository"),
		Author: Get("GIT_AUTHOR_NAME", "penpot-git"),
		Email:  Get("GIT_AUTHOR_EMAIL", "penpot-git@localhost"),
		Git: gitsync.GitAuth{
			Username:   Get("GIT_USERNAME", ""),
			TokenFile:  Get("GIT_TOKEN_FILE", ""),
			KeyFile:    Get("GIT_SSH_KEY_FILE", ""),
			KnownHosts: Get("GIT_KNOWN_HOSTS_FILE", ""),
		},
	}, nil
}
