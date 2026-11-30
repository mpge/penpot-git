package penpot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fileID = "cccccccc-0000-0000-0000-000000000003"
const assetID = "11111111-2222-3333-4444-555555555555"

func fakePenpot(t *testing.T, end string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/rpc/command/get-all-projects", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"id":"p1","name":"Site","teamName":"Team A"},{"id":"p2","name":"Gone","teamName":"Team A","deletedAt":"2026-01-01"}]`)
	})
	mux.HandleFunc("POST /api/rpc/command/get-project-files", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if in["projectId"] != "p1" {
			t.Errorf("asked for files of project %q", in["projectId"])
		}
		io.WriteString(w, `[{"id":"`+fileID+`","name":"Home","revn":7},{"id":"x","name":"old","deleted-at":"2026-01-01"}]`)
	})
	mux.HandleFunc("POST /api/rpc/command/export-binfile", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		if in["fileId"] != fileID || in["includeLibraries"] != true {
			t.Errorf("unexpected export request %v", in)
		}
		io.WriteString(w, "event: progress\ndata: {\"~:section\":\"~:file\"}\n\n"+end)
	})
	mux.HandleFunc("GET /assets/by-id/"+assetID, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "PK-data") })
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestFilesSkipsDeleted(t *testing.T) {
	c, err := New(fakePenpot(t, "").URL+"/", "secret")
	if err != nil {
		t.Fatal(err)
	}
	files, err := c.Files(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := File{ID: fileID, Name: "Home", Project: "Site", Team: "Team A", Revision: 7}
	if len(files) != 1 || files[0] != want {
		t.Fatalf("got %+v", files)
	}
}

func TestRejectedToken(t *testing.T) {
	c, _ := New(fakePenpot(t, "").URL, "wrong")
	_, err := c.Files(context.Background())
	if err == nil || !strings.Contains(err.Error(), "rejected the access token") {
		t.Fatalf("got %v", err)
	}
}

func export(t *testing.T, end string, limit int64) (string, error) {
	t.Helper()
	c, err := New(fakePenpot(t, end).URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if limit > 0 {
		c.MaxExport = limit
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "out.penpot"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := c.Export(context.Background(), fileID, f); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(f.Name())
	return string(raw), err
}

func TestExportFormats(t *testing.T) {
	for name, data := range map[string]string{
		"string":     `"https://elsewhere.example/assets/by-id/` + assetID + `"`,
		"tagged map": `{"~#uri":"https://elsewhere.example/assets/by-id/` + assetID + `"}`,
		"tagged":     `["~#uri","https://elsewhere.example/assets/by-id/` + assetID + `"]`,
		"shorthand":  `"~rhttps://elsewhere.example/assets/by-id/` + assetID + `"`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := export(t, "event: end\ndata: "+data+"\n\n", 0)
			if err != nil || got != "PK-data" {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestExportFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		end, want string
		limit     int64
	}{
		"error event": {"event: error\ndata: {\"~:type\":\"~:not-found\",\"~:hint\":\"file not found\"}\n\n", "file not found", 0},
		"cut short":   {"", "before finishing", 0},
		"odd address": {"event: end\ndata: \"https://x/other/" + assetID + "\"\n\n", "unexpected download address", 0},
		"odd data":    {"event: end\ndata: {\"~#uri\":{\"~#uri\":\"x\"}}\n\n", "unexpected response", 0},
		"too large":   {"event: end\ndata: \"https://x/assets/by-id/" + assetID + "\"\n\n", "larger than", 3},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := export(t, tc.end, tc.limit); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNewRejectsBadInput(t *testing.T) {
	for _, u := range []string{"", "penpot.example", "ftp://x", "file:///etc", "http://penpot.example.com", "http://192.0.2.1"} {
		if _, err := New(u, "t"); err == nil {
			t.Errorf("accepted %q", u)
		}
	}
	if _, err := New("https://x", ""); err == nil {
		t.Error("accepted an empty token")
	}
}

func TestTokenIsNotSentToOtherAddresses(t *testing.T) {
	var got []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		io.WriteString(w, "PK-data")
	}))
	defer other.Close()
	for _, code := range []int{301, 302, 303, 307, 308} {
		s := httptest.NewServer(http.RedirectHandler(other.URL, code))
		c, _ := New(s.URL, "secret")
		if _, err := c.Files(context.Background()); err == nil {
			t.Errorf("%d: the API followed a redirect", code)
		}
		s.Close()
	}
	if len(got) != 0 {
		t.Errorf("the other server was contacted: %q", got)
	}
}

func TestStorageRedirectDropsTheToken(t *testing.T) {
	var auth []string
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		io.WriteString(w, "PK-data")
	}))
	defer storage.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			io.WriteString(w, "event: end\ndata: \"https://x/assets/by-id/"+assetID+"\"\n\n")
			return
		}
		http.Redirect(w, r, storage.URL, http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	c, _ := New(s.URL, "secret")
	f, _ := os.Create(filepath.Join(t.TempDir(), "x"))
	defer f.Close()
	if err := c.Export(context.Background(), fileID, f); err != nil {
		t.Fatal(err)
	}
	if len(auth) != 1 || auth[0] != "" {
		t.Errorf("storage saw %q", auth)
	}
}
