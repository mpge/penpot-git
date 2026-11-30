// Package penpot is a small client for the parts of Penpot's RPC API that are
// needed to list and export files.
package penpot

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// DefaultMaxExport is the largest export the client downloads.
const DefaultMaxExport = 2 << 30

var assetPath = regexp.MustCompile(`/assets/by-id/([0-9a-fA-F-]{36})$`)

// File is a Penpot file and where it lives.
type File struct {
	ID       string
	Name     string
	Project  string
	Team     string
	Revision int64
}

// Client talks to one Penpot instance with one access token.
type Client struct {
	base      *url.URL
	token     string
	http      *http.Client
	MaxExport int64
}

// New returns a client. baseURL is the address people open in a browser.
func New(baseURL, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("invalid Penpot URL %q", baseURL)
	}
	if token == "" {
		return nil, errors.New("a Penpot access token is required")
	}
	return &Client{
		base:      u,
		token:     token,
		http:      &http.Client{Timeout: 15 * time.Minute},
		MaxExport: DefaultMaxExport,
	}, nil
}

func (c *Client) endpoint(path string) string {
	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	return u.String()
}

func (c *Client) do(ctx context.Context, method, target string, body io.Reader, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	// Go drops this header if a response redirects to another host.
	req.Header.Set("Authorization", "Token "+c.token)
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "penpot-git")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(req)
}

func (c *Client) call(ctx context.Context, command string, params any, accept string) (*http.Response, error) {
	payload, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	res, err := c.do(ctx, http.MethodPost, c.endpoint("/api/rpc/command/"+command), bytes.NewReader(payload), accept)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, statusError(command, res)
	}
	return res, nil
}

func statusError(what string, res *http.Response) error {
	if res.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%s: Penpot rejected the access token", what)
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 300))
	return fmt.Errorf("%s: Penpot answered %s: %s", what, res.Status, strings.TrimSpace(string(body)))
}

type record map[string]any

// text reads a field under its camelCase or kebab-case name.
func (r record) text(names ...string) string {
	for _, n := range names {
		if s, ok := r[n].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func (r record) deleted() bool { return r.text("deletedAt", "deleted-at") != "" }

func (c *Client) list(ctx context.Context, command string, params any) ([]record, error) {
	res, err := c.call(ctx, command, params, "application/json")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out []record
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("%s: unexpected response: %w", command, err)
	}
	return out, nil
}

// Files lists every file the token can edit, across all teams.
func (c *Client) Files(ctx context.Context) ([]File, error) {
	projects, err := c.list(ctx, "get-all-projects", struct{}{})
	if err != nil {
		return nil, err
	}
	var files []File
	for _, p := range projects {
		id := p.text("id")
		if id == "" {
			return nil, errors.New("get-all-projects: a project has no id")
		}
		if p.deleted() {
			continue
		}
		found, err := c.list(ctx, "get-project-files", map[string]string{"projectId": id})
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			if f.deleted() {
				continue
			}
			if f.text("id") == "" {
				return nil, errors.New("get-project-files: a file has no id")
			}
			revn, _ := f["revn"].(float64)
			files = append(files, File{
				ID:       f.text("id"),
				Name:     f.text("name"),
				Project:  p.text("name"),
				Team:     p.text("teamName", "team-name"),
				Revision: int64(revn),
			})
		}
	}
	return files, nil
}

// Export writes a file's .penpot archive, with the libraries it uses, to dst.
func (c *Client) Export(ctx context.Context, fileID string, dst *os.File) error {
	res, err := c.call(ctx, "export-binfile", map[string]any{
		"fileId":           fileID,
		"includeLibraries": true,
		"embedAssets":      false,
	}, "text/event-stream")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	location, err := readExportEvents(res.Body)
	if err != nil {
		return err
	}
	match := assetPath.FindStringSubmatch(location)
	if match == nil {
		return errors.New("export-binfile: unexpected download address")
	}
	// Only the id is used, so the token never goes to an address Penpot names.
	return c.download(ctx, c.endpoint("/assets/by-id/"+match[1]), dst)
}

func (c *Client) download(ctx context.Context, target string, dst io.Writer) error {
	res, err := c.do(ctx, http.MethodGet, target, nil, "*/*")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return statusError("download", res)
	}
	n, err := io.Copy(dst, io.LimitReader(res.Body, c.MaxExport+1))
	if err != nil {
		return err
	}
	if n > c.MaxExport {
		return fmt.Errorf("download: export is larger than %d bytes", c.MaxExport)
	}
	if n == 0 {
		return errors.New("download: export is empty")
	}
	return nil
}

// readExportEvents follows the server-sent events of an export until it ends.
func readExportEvents(r io.Reader) (string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	var event string
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			switch event {
			case "end":
				return transitText(data)
			case "error":
				return "", fmt.Errorf("export-binfile: %s", transitError(data))
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("export-binfile: %w", err)
	}
	return "", errors.New("export-binfile: Penpot closed the connection before finishing")
}

// transitText reads a string or URI in transit's verbose JSON form.
func transitText(data string) (string, error) {
	var value any
	if err := json.Unmarshal([]byte(data), &value); err != nil {
		return "", fmt.Errorf("export-binfile: unexpected response: %w", err)
	}
	for {
		switch v := value.(type) {
		case string:
			return strings.TrimPrefix(v, "~r"), nil
		case map[string]any:
			if len(v) == 1 {
				for tag, inner := range v {
					if strings.HasPrefix(tag, "~#") {
						value = inner
					}
				}
				if _, same := value.(map[string]any); !same {
					continue
				}
			}
		case []any:
			if len(v) == 2 {
				if tag, ok := v[0].(string); ok && strings.HasPrefix(tag, "~#") {
					value = v[1]
					continue
				}
			}
		}
		return "", errors.New("export-binfile: unexpected response")
	}
}

func transitError(data string) string {
	var value map[string]any
	if json.Unmarshal([]byte(data), &value) == nil {
		for _, key := range []string{"~:hint", "~:code", "~:type"} {
			if s, ok := value[key].(string); ok && s != "" {
				return strings.TrimPrefix(s, "~:")
			}
		}
	}
	return "Penpot reported an error"
}
