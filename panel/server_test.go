package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const password = "correct horse battery"

type content struct{ *bytes.Reader }

func (content) Close() error { return nil }

func options() Options {
	return Options{
		Name: "Test", Action: "Go", HistoryName: "History", PublicURL: "https://backup.example.com", PenpotURL: "https://penpot.example.com",
		Password: password,
		Run:      func(context.Context, string) (string, error) { return "done", nil },
		History:  func(context.Context) ([]Item, error) { return []Item{{ID: "a", Title: "A", Download: true}}, nil },
		Open: func(_ context.Context, id string) (Download, error) {
			if id != "a" {
				return Download{}, errors.New("not found")
			}
			return Download{Name: "a.age", Content: content{bytes.NewReader([]byte("secret bytes"))}}, nil
		},
	}
}

func server(t *testing.T, change func(*Options)) *Server {
	t.Helper()
	o := options()
	if change != nil {
		change(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func call(s http.Handler, method, path, pass, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if pass != "" {
		r.Header.Set("Authorization", "Bearer "+pass)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestAPIRequiresPassword(t *testing.T) {
	s := server(t, nil)
	for _, c := range [][2]string{{"GET", "/api/status"}, {"POST", "/api/run"}, {"POST", "/api/links"}} {
		for _, pass := range []string{"", "wrong"} {
			if w := call(s, c[0], c[1], pass, "{}"); w.Code != http.StatusUnauthorized {
				t.Errorf("%v with %q: %d", c, pass, w.Code)
			}
		}
	}
	if w := call(s, "GET", "/api/status", password, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"title":"A"`) {
		t.Errorf("status: %d %s", w.Code, w.Body)
	}
}

func TestLocksOutGuessing(t *testing.T) {
	s := server(t, nil)
	for range 10 {
		call(s, "GET", "/api/status", "wrong", "")
	}
	if w := call(s, "GET", "/api/status", password, ""); w.Code != http.StatusTooManyRequests {
		t.Errorf("got %d", w.Code)
	}
}

func TestRequestsWithoutThePasswordHeaderDoNotLockAnyoneOut(t *testing.T) {
	s := server(t, nil)
	for range 50 {
		if w := call(s, "GET", "/api/status", "", ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("got %d", w.Code)
		}
	}
	if w := call(s, "GET", "/api/status", password, ""); w.Code != http.StatusOK {
		t.Errorf("the admin was locked out: %d", w.Code)
	}
}

// httptest requests come from 192.0.2.1.
func TestForwardedHeader(t *testing.T) {
	forged := server(t, nil)
	for range 10 {
		call(forged, "GET", "/api/status", "wrong", "", "X-Forwarded-For", "198.51.100.1")
	}
	if w := call(forged, "GET", "/api/status", password, "", "X-Forwarded-For", "198.51.100.2"); w.Code != http.StatusTooManyRequests {
		t.Errorf("an untrusted header avoided the limit: %d", w.Code)
	}
	other := server(t, func(o *Options) { o.TrustedProxies, _ = ParseProxies("10.0.0.0/8") })
	for range 10 {
		call(other, "GET", "/api/status", "wrong", "", "X-Forwarded-For", "198.51.100.1")
	}
	if w := call(other, "GET", "/api/status", password, "", "X-Forwarded-For", "198.51.100.2"); w.Code != http.StatusTooManyRequests {
		t.Errorf("a peer outside the trusted networks was believed: %d", w.Code)
	}
	trusted := server(t, func(o *Options) { o.TrustedProxies, _ = ParseProxies("10.0.0.0/8, 192.0.2.1") })
	for i := range 10 {
		call(trusted, "GET", "/api/status", "wrong", "", "X-Forwarded-For", "203.0.113."+string(rune('0'+i))+", 198.51.100.1")
	}
	if w := call(trusted, "GET", "/api/status", password, "", "X-Forwarded-For", "192.0.2.9, 198.51.100.1"); w.Code != http.StatusTooManyRequests {
		t.Errorf("a forged first value avoided the limit: %d", w.Code)
	}
	if w := call(trusted, "GET", "/api/status", password, "", "X-Forwarded-For", "198.51.100.2"); w.Code != http.StatusOK {
		t.Errorf("another client was blocked: %d", w.Code)
	}
	for i := range 10 {
		call(trusted, "GET", "/api/status", "wrong", "", "X-Forwarded-For", "2001:db8::"+string(rune('0'+i)))
	}
	if w := call(trusted, "GET", "/api/status", password, "", "X-Forwarded-For", "2001:db8::ffff"); w.Code != http.StatusTooManyRequests {
		t.Errorf("changing IPv6 address avoided the limit: %d", w.Code)
	}
}

// stuck never finishes writing a response.
type stuck struct {
	http.ResponseWriter
	in, out chan struct{}
}

func (s stuck) Write(p []byte) (int, error) { close(s.in); <-s.out; return len(p), nil }

func TestASlowClientDoesNotBlockRuns(t *testing.T) {
	s := server(t, nil)
	w := stuck{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	r := httptest.NewRequest("GET", "/api/status", nil)
	r.Header.Set("Authorization", "Bearer "+password)
	go s.ServeHTTP(w, r)
	<-w.in
	done := make(chan error)
	go func() { done <- s.begin(false) }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("a run was blocked")
	}
	close(w.out)
}

func TestStopsAStuckRun(t *testing.T) {
	s := server(t, func(o *Options) {
		o.MaxRun = 20 * time.Millisecond
		o.Run = func(ctx context.Context, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	})
	call(s, "POST", "/api/run", password, "{}")
	s.wait.Wait()
	if w := call(s, "GET", "/api/status", password, ""); !strings.Contains(w.Body.String(), "stopped after") || !strings.Contains(w.Body.String(), `"running":false`) {
		t.Errorf("%s", w.Body)
	}
}

func TestManualRunsAreSpacedOut(t *testing.T) {
	s := server(t, func(o *Options) { o.MinInterval = time.Hour })
	if w := call(s, "POST", "/api/run", password, "{}"); w.Code != http.StatusAccepted {
		t.Fatalf("first: %d", w.Code)
	}
	s.wait.Wait()
	if w := call(s, "POST", "/api/run", password, "{}"); w.Code != http.StatusTooManyRequests {
		t.Errorf("second: %d", w.Code)
	}
	if s.begin(false) != nil {
		t.Error("the schedule was held up")
	}
}

func createLink(t *testing.T, s http.Handler) string {
	t.Helper()
	var out struct{ Path string }
	json.Unmarshal(call(s, "POST", "/api/links", password, `{"id":"a"}`).Body.Bytes(), &out)
	if !strings.HasPrefix(out.Path, "/download/") {
		t.Fatalf("path %q", out.Path)
	}
	return out.Path
}

func TestDownloadLinkWorksOnce(t *testing.T) {
	s := server(t, nil)
	path := createLink(t, s)
	w := call(s, "GET", path, "", "", "Range", "bytes=0-1")
	if w.Code != http.StatusOK || w.Body.String() != "secret bytes" || !strings.Contains(w.Header().Get("Content-Disposition"), "a.age") {
		t.Fatalf("%d %q %v", w.Code, w.Body, w.Header())
	}
	if w := call(s, "GET", path, "", ""); w.Code != http.StatusNotFound {
		t.Errorf("second use: %d", w.Code)
	}
	if w := call(s, "GET", "/download/guess", "", ""); w.Code != http.StatusNotFound {
		t.Errorf("guess: %d", w.Code)
	}
}

func TestDownloadLinkExpires(t *testing.T) {
	s := server(t, nil)
	path := createLink(t, s)
	s.mu.Lock()
	for k, l := range s.links {
		l.expires = time.Now().Add(-time.Second)
		s.links[k] = l
	}
	s.mu.Unlock()
	if w := call(s, "GET", path, "", ""); w.Code != http.StatusNotFound {
		t.Errorf("got %d", w.Code)
	}
}

func TestOnlyOneRunAtATime(t *testing.T) {
	release := make(chan struct{})
	s := server(t, func(o *Options) {
		o.Run = func(_ context.Context, m string) (string, error) { <-release; return m, nil }
	})
	if w := call(s, "POST", "/api/run", password, `{"message":"hi"}`); w.Code != http.StatusAccepted {
		t.Fatalf("first: %d", w.Code)
	}
	if w := call(s, "POST", "/api/run", password, "{}"); w.Code != http.StatusConflict {
		t.Errorf("second: %d", w.Code)
	}
	close(release)
	s.wait.Wait()
	if w := call(s, "GET", "/api/status", password, ""); !strings.Contains(w.Body.String(), `"summary":"hi"`) {
		t.Errorf("status: %s", w.Body)
	}
}

func TestHeaders(t *testing.T) {
	s := server(t, nil)
	w := call(s, "GET", "/manifest.json", "", "")
	if w.Header().Get("Access-Control-Allow-Origin") != "https://penpot.example.com" {
		t.Errorf("manifest CORS: %v", w.Header())
	}
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m["code"] != "/plugin.js" || m["permissions"] == nil {
		t.Errorf("manifest: %s %v", w.Body, err)
	}
	w = call(s, "GET", "/", "", "")
	body, _ := io.ReadAll(w.Body)
	if w.Code != 200 || !strings.Contains(string(body), "<h1>Test</h1>") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self' https://penpot.example.com") {
		t.Errorf("index: %d %s %v", w.Code, body, w.Header())
	}
	if w = call(s, "GET", "/api/status", password, ""); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("the API allows other origins")
	}
}

func TestRefusesUnsafeOptions(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"short password": func(o *Options) { o.Password = "short" },
		"same origin":    func(o *Options) { o.PublicURL = "https://PENPOT.example.com/backup" },
		"default port":   func(o *Options) { o.PublicURL = "https://penpot.example.com:443" },
		"other port":     func(o *Options) { o.PublicURL = "https://penpot.example.com:8443" },
		"trailing dot":   func(o *Options) { o.PublicURL = "https://penpot.example.com./" },
		"plain http":     func(o *Options) { o.PublicURL = "http://backup.example.com" },
		"bad URL":        func(o *Options) { o.PenpotURL = "penpot" },
	} {
		o := options()
		change(&o)
		if _, err := New(o); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSchedule(t *testing.T) {
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"03:00": time.Date(2026, 11, 29, 3, 0, 0, 0, time.UTC),
		"02:00": time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC),
		"6h":    now.Add(6 * time.Hour),
		"off":   {},
	} {
		s, err := ParseSchedule(in)
		if err != nil || !s.Next(now).Equal(want) {
			t.Errorf("%s: %v, %v", in, s.Next(now), err)
		}
	}
	for _, in := range []string{"1m", "25:00", "soon"} {
		if _, err := ParseSchedule(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}
