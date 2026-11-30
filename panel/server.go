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
	"net/http"
	"net/netip"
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
	// TrustedProxies may name the client in X-Forwarded-For.
	TrustedProxies []netip.Prefix
	// MaxRun stops a run that takes longer. Zero means two hours.
	MaxRun time.Duration
	// MinInterval is the shortest time between runs started from the panel.
	MinInterval time.Duration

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
	started time.Time
	manual  time.Time
	warned  bool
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
	penpot, host, err := originOf(o.PenpotURL)
	if err != nil {
		return nil, fmt.Errorf("invalid Penpot URL: %w", err)
	}
	_, panelHost, err := originOf(o.PublicURL)
	if err != nil {
		return nil, fmt.Errorf("invalid panel URL: %w", err)
	}
	// Cookies ignore the port, so a different port is not enough.
	if host == panelHost {
		return nil, errors.New("the panel must not share Penpot's host name, because the plugin could then reach your Penpot session; use a subdomain")
	}
	if o.MaxRun == 0 {
		o.MaxRun = 2 * time.Hour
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

// originOf returns an address's origin and host name. Plain http is accepted
// only for this machine and names without a dot, such as containers.
func originOf(raw string) (origin, host string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", fmt.Errorf("%q is not an http or https address", raw)
	}
	host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	ip, err := netip.ParseAddr(host)
	local := err == nil && ip.IsLoopback() || err != nil && !strings.Contains(host, ".")
	if u.Scheme == "http" && !local {
		return "", "", fmt.Errorf("%q must use https", raw)
	}
	return strings.ToLower(u.Scheme + "://" + u.Host), host, nil
}

// ParseProxies reads a comma-separated list of addresses and networks.
func ParseProxies(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			a, err := netip.ParseAddr(item)
			if err != nil {
				return nil, fmt.Errorf("%q is not an address or network", item)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		out = append(out, p.Masked())
	}
	return out, nil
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
		http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		// Only a real attempt counts. Other sites can make a browser send
		// requests here, but not with this header.
		password, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			fail(w, http.StatusUnauthorized, "Enter the panel password.")
			return
		}
		client := s.client(r)
		if !s.limiter.allow(client) {
			fail(w, http.StatusTooManyRequests, "Too many attempts. Wait 15 minutes.")
			return
		}
		digest := sha256.Sum256([]byte(password))
		if subtle.ConstantTimeCompare(digest[:], s.digest[:]) != 1 {
			s.limiter.fail(client)
			fail(w, http.StatusUnauthorized, "Wrong password.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		next(w, r)
	}
}

// client returns what attempts are counted by: an IPv4 address, or an IPv6
// network, since one person usually has a whole network.
func (s *Server) client(r *http.Request) string {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	ip := peer.Addr().Unmap().WithZone("")
	if forwarded := r.Header.Values("X-Forwarded-For"); len(forwarded) > 0 {
		if s.trusted(ip) {
			// The last value is the one the proxy added; earlier ones can be forged.
			values := strings.Split(strings.Join(forwarded, ","), ",")
			if a, err := netip.ParseAddr(strings.TrimSpace(values[len(values)-1])); err == nil {
				ip = a.Unmap().WithZone("")
			}
		} else {
			s.warnProxy(ip)
		}
	}
	if ip.Is6() {
		if p, err := ip.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}

func (s *Server) trusted(ip netip.Addr) bool {
	for _, p := range s.opts.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) warnProxy(ip netip.Addr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.warned {
		s.warned = true
		slog.Warn("a proxy is not trusted, so everyone behind it shares one attempt limit; add it to TRUSTED_PROXIES", "proxy", ip)
	}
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
	body := map[string]any{
		"name": s.opts.Name, "action": s.opts.Action, "message": s.opts.Message,
		"historyName": s.opts.HistoryName, "running": s.running, "last": s.last, "items": items,
	}
	if !s.next.IsZero() {
		body["next"] = s.next
	}
	if s.running {
		body["started"] = s.started
	}
	s.mu.Unlock() // Before writing, which a slow client can hold up.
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
	switch s.begin(true) {
	case errBusy:
		fail(w, http.StatusConflict, "Already running.")
		return
	case errTooSoon:
		fail(w, http.StatusTooManyRequests, "The last one was started a moment ago. Try again later.")
		return
	}
	go s.execute(in.Message)
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

var (
	errBusy    = errors.New("already running")
	errTooSoon = errors.New("too soon")
)

func (s *Server) begin(manual bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.running || s.base.Err() != nil {
		return errBusy
	}
	if manual {
		if now.Sub(s.manual) < s.opts.MinInterval {
			return errTooSoon
		}
		s.manual = now
	}
	s.running, s.started = true, now
	s.wait.Add(1)
	return nil
}

func (s *Server) execute(message string) {
	defer s.wait.Done()
	started := time.Now()
	ctx, cancel := context.WithTimeout(s.base, s.opts.MaxRun)
	defer cancel()
	summary, err := s.opts.Run(ctx, message)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("stopped after %s: %w", s.opts.MaxRun, err)
	}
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
			if s.begin(false) == nil {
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
	if len(s.links) >= 100 {
		s.mu.Unlock()
		fail(w, http.StatusTooManyRequests, "Too many links. Wait two minutes.")
		return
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
	swept  time.Time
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
	if len(l.seen) >= 10_000 && now.Sub(l.swept) > time.Minute {
		l.swept = now
		for c, a := range l.seen {
			if now.After(a.until) {
				delete(l.seen, c)
			}
		}
	}
	a, known := l.seen[client]
	if !known && len(l.seen) >= 10_000 {
		return // Full: guessing a 16-character password this way still takes forever.
	}
	a.count++
	a.until = now.Add(l.window)
	l.seen[client] = a
}
