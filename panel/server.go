// Package panel serves the Penpot plugin and the password-protected API behind it.
package panel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

//go:embed static
var static embed.FS

// MinPassword is the shortest panel password accepted.
const MinPassword = 16

// Item is one row in the panel's history.
type Item struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail"`
	Time     time.Time `json:"time"`
	Size     int64     `json:"size,omitempty"`
	Download bool      `json:"download"`
}

// Download is an opened item.
type Download struct {
	Name    string
	Time    time.Time
	Content io.ReadSeekCloser
}

// Options configures a panel.
type Options struct {
	Name        string
	PluginID    string
	Description string
	Action      string // Button label, such as "Commit now".
	Message     bool   // Ask for an optional message.
	HistoryName string

	PublicURL string // Address of this service, on a different origin than Penpot.
	PenpotURL string
	Password  string
	// TrustProxy reads the client address from X-Forwarded-For. Enable it only
	// behind a proxy that sets that header.
	TrustProxy bool

	Schedule Schedule
	Run      func(ctx context.Context, message string) (string, error)
	History  func(ctx context.Context) ([]Item, error)
	Open     func(ctx context.Context, id string) (Download, error)
}

// Server is an http.Handler that also runs the schedule.
type Server struct {
	opts    Options
	digest  [32]byte
	origin  string
	mux     *http.ServeMux
	limiter *limiter

	mu      sync.Mutex
	running bool
	last    *outcome
	next    time.Time
	links   map[string]link
	base    context.Context
	wait    sync.WaitGroup
}

type outcome struct {
	OK      bool      `json:"ok"`
	Summary string    `json:"summary"`
	Time    time.Time `json:"time"`
}

type link struct {
	id      string
	expires time.Time
}

// New checks the options and returns a Server.
func New(o Options) (*Server, error) {
	if len(o.Password) < MinPassword {
		return nil, fmt.Errorf("the panel password needs at least %d characters", MinPassword)
	}
	penpot, err := originOf(o.PenpotURL)
	if err != nil {
		return nil, fmt.Errorf("Penpot URL: %w", err)
	}
	public, err := originOf(o.PublicURL)
	if err != nil {
		return nil, fmt.Errorf("panel URL: %w", err)
	}
	if penpot == public {
		return nil, errors.New("the panel must not share Penpot's address, because the plugin could then reach your Penpot session; use a subdomain")
	}
	s := &Server{
		opts:    o,
		digest:  sha256.Sum256([]byte(o.Password)),
		origin:  penpot,
		mux:     http.NewServeMux(),
		limiter: newLimiter(10, 15*time.Minute),
		links:   map[string]link{},
		base:    context.Background(),
	}
	s.routes()
	return s, nil
}

func originOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("%q is not an http or https address", raw)
	}
	return strings.ToLower(u.Scheme + "://" + u.Host), nil
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok\n") })
	s.mux.HandleFunc("GET /manifest.json", s.manifest)
	for _, name := range []string{"plugin.js", "app.js", "style.css", "icon.svg"} {
		s.mux.HandleFunc("GET /"+name, s.asset(name))
	}
	s.mux.HandleFunc("GET /{$}", s.asset("index.html"))
	s.mux.HandleFunc("GET /api/status", s.protected(s.status))
	s.mux.HandleFunc("POST /api/run", s.protected(s.start))
	if s.opts.Open != nil {
		s.mux.HandleFunc("POST /api/links", s.protected(s.createLink))
		s.mux.HandleFunc("GET /download/{token}", s.download)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'self' "+s.origin)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

// manifest and plugin code are loaded by Penpot's own page, so only that
// origin may read them. Neither contains anything secret.
func (s *Server) manifest(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", s.origin)
	writeJSON(w, http.StatusOK, map[string]any{
		"name":        s.opts.Name,
		"description": s.opts.Description,
		"code":        "/plugin.js",
		"icon":        "/icon.svg",
		"version":     1,
		"permissions": []string{},
	})
}

func (s *Server) asset(name string) http.HandlerFunc {
	body, err := static.ReadFile("static/" + name)
	if err != nil {
		panic(err)
	}
	text := strings.NewReplacer("{{name}}", s.opts.Name).Replace(string(body))
	kind := mime.TypeByExtension(name[strings.LastIndex(name, "."):])
	if strings.HasSuffix(name, ".js") {
		kind = "text/javascript; charset=utf-8"
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", kind)
		if name == "plugin.js" || name == "icon.svg" {
			w.Header().Set("Access-Control-Allow-Origin", s.origin)
		}
		io.WriteString(w, text)
	}
}

func (s *Server) protected(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		client := s.client(r)
		if !s.limiter.allow(client) {
			fail(w, http.StatusTooManyRequests, "Too many attempts. Wait 15 minutes.")
			return
		}
		password, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		digest := sha256.Sum256([]byte(password))
		if !ok || subtle.ConstantTimeCompare(digest[:], s.digest[:]) != 1 {
			s.limiter.fail(client)
			fail(w, http.StatusUnauthorized, "Wrong password.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		next(w, r)
	}
}

func (s *Server) client(r *http.Request) string {
	if s.opts.TrustProxy {
		// The last value is the one the proxy added; earlier ones can be forged.
		values := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if ip := net.ParseIP(strings.TrimSpace(values[len(values)-1])); ip != nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	items, err := s.opts.History(r.Context())
	if err != nil {
		slog.Error("history", "error", err)
		fail(w, http.StatusInternalServerError, "The history could not be read. See the service log.")
		return
	}
	if items == nil {
		items = []Item{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	body := map[string]any{
		"name": s.opts.Name, "action": s.opts.Action, "message": s.opts.Message,
		"historyName": s.opts.HistoryName, "running": s.running, "last": s.last, "items": items,
	}
	if !s.next.IsZero() {
		body["next"] = s.next
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "The request could not be read.")
		return
	}
	if !s.begin() {
		fail(w, http.StatusConflict, "Already running.")
		return
	}
	go s.execute(in.Message)
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

func (s *Server) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running || s.base.Err() != nil {
		return false
	}
	s.running = true
	s.wait.Add(1)
	return true
}

func (s *Server) execute(message string) {
	defer s.wait.Done()
	started := time.Now()
	summary, err := s.opts.Run(s.base, message)
	result := &outcome{OK: err == nil, Summary: summary, Time: time.Now().UTC()}
	if err != nil {
		result.Summary = err.Error()
		slog.Error("run failed", "error", err)
	} else {
		slog.Info("run finished", "result", summary, "took", time.Since(started).Round(time.Second))
	}
	s.mu.Lock()
	s.running, s.last = false, result
	s.mu.Unlock()
}

// RunSchedule runs on schedule until ctx ends, then waits for the current run.
func (s *Server) RunSchedule(ctx context.Context) {
	s.mu.Lock()
	s.base = ctx
	s.mu.Unlock()
	defer s.wait.Wait()
	for {
		next := s.opts.Schedule.Next(time.Now())
		s.mu.Lock()
		s.next = next
		s.mu.Unlock()
		if next.IsZero() {
			<-ctx.Done()
			return
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if s.begin() {
				s.execute("")
			} else {
				slog.Warn("skipped a scheduled run because one is still going")
			}
		}
	}
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.ID == "" {
		fail(w, http.StatusBadRequest, "Choose an item to download.")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		fail(w, http.StatusInternalServerError, "A link could not be created.")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now()
	s.mu.Lock()
	for t, l := range s.links {
		if now.After(l.expires) {
			delete(s.links, t)
		}
	}
	s.links[token] = link{id: in.ID, expires: now.Add(2 * time.Minute)}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"path": "/download/" + token})
}

// download accepts a link once, within two minutes of its creation.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	s.mu.Lock()
	l, ok := s.links[token]
	delete(s.links, token)
	s.mu.Unlock()
	if !ok || time.Now().After(l.expires) {
		fail(w, http.StatusNotFound, "This link has expired. Create a new one.")
		return
	}
	d, err := s.opts.Open(r.Context(), l.id)
	if err != nil {
		slog.Error("download", "error", err)
		fail(w, http.StatusNotFound, "That file is not available.")
		return
	}
	defer d.Content.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.Name}))
	r.Header.Del("Range") // The link works once, so a partial request would waste it.
	http.ServeContent(w, r, "", d.Time, d.Content)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// limiter counts failed attempts per client.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	seen   map[string]attempts
}

type attempts struct {
	count int
	until time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, seen: map[string]attempts{}}
}

func (l *limiter) allow(client string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.seen[client]
	if ok && time.Now().After(a.until) {
		delete(l.seen, client)
		return true
	}
	return a.count < l.max
}

func (l *limiter) fail(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.seen) > 10_000 {
		for c, a := range l.seen {
			if now.After(a.until) {
				delete(l.seen, c)
			}
		}
	}
	a := l.seen[client]
	a.count++
	a.until = now.Add(l.window)
	l.seen[client] = a
}
