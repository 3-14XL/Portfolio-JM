package projects

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://exemple.fr":      "https://exemple.fr",
		"exemple.fr":              "https://exemple.fr",
		"javascript:alert(1)":     "",
		"ftp://exemple.fr/x":      "",
		"data:text/html,<b>x</b>": "",
		"":                        "",
	} {
		if got := webURL(in); got != want {
			t.Errorf("webURL(%q) = %q, attendu %q", in, got, want)
		}
	}
}

func TestFiltreEtOrdre(t *testing.T) {
	repos := []ghRepo{
		{Name: "ancien", CreatedAt: "2024-01-01T00:00:00Z"},
		{Name: "fork", Fork: true, CreatedAt: "2026-01-01T00:00:00Z"},
		{Name: githubUser, CreatedAt: "2026-02-01T00:00:00Z"}, // dépôt de profil
		{Name: "recent-app", CreatedAt: "2025-06-01T00:00:00Z"},
	}
	got := projectsFromRepos(repos)
	if len(got) != 2 || got[0].Title != "Recent App" || got[1].Title != "Ancien" {
		t.Errorf("résultat inattendu : %+v", got)
	}
}

// Le jeton GitHub ne doit jamais partir vers une autre adresse que api.github.com.
func TestJetonPasEnvoyeAilleurs(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "secret")
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Write([]byte(`[{"name":"demo","html_url":"https://github.com/x/demo","created_at":"2026-01-01T00:00:00Z"}]`))
	}))
	defer srv.Close()

	old := githubAPI
	githubAPI = srv.URL
	defer func() { githubAPI = old }()

	list, err := fetchGitHubProjects(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("lecture : %v, %v", list, err)
	}
	if auth != "" {
		t.Errorf("jeton envoyé à %s", srv.URL)
	}
}

func TestMethodeRefusee(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler(rec, httptest.NewRequest(http.MethodPost, "/api/projects", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST : code %d, attendu 405", rec.Code)
	}
}
