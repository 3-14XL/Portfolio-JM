package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFichiersCachesRefuses(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte("SMTP_PASS=secret"), 0o600)
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dir, "app.css"), []byte("body{}"), 0o600)
	h := http.StripPrefix("/statics/", http.FileServer(noListFS{http.Dir(dir)}))

	for path, want := range map[string]int{
		"/statics/.env": 404, "/statics/.git/config": 404, "/statics/": 404, "/statics/app.css": 200,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s : code %d, attendu %d", path, rec.Code, want)
		}
	}
}

func TestPagesEnLectureSeule(t *testing.T) {
	rec := httptest.NewRecorder()
	servePage("/", "main.go").ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / : code %d, attendu 405", rec.Code)
	}
}
