package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func resetAll() {
	perIP.reset()
	perEmail.reset()
	global.reset()
	seen.reset()
	used.reset()
}

// oldToken : jeton émis il y a ~10 s (passe le délai minimum de remplissage).
// Chaque appel donne un jeton différent, comme deux visites de la page.
var tokenCount int

func oldToken() string {
	tokenCount++
	return newToken(time.Now().Add(-10*time.Second - time.Duration(tokenCount)*time.Millisecond))
}

func valid() url.Values {
	return url.Values{
		"nom": {"Maugis"}, "prenom": {"Johann"}, "email": {"test@example.com"},
		"message": {"Bonjour, ceci est un test."}, "token": {oldToken()},
	}
}

func post(t *testing.T, v url.Values, origin string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/contact", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	ContactHandler(rec, req)
	return rec
}

func expect(t *testing.T, name string, v url.Values, want int) {
	t.Helper()
	resetAll()
	if rec := post(t, v, ""); rec.Code != want {
		t.Errorf("%s : code %d, attendu %d (%s)", name, rec.Code, want, strings.TrimSpace(rec.Body.String()))
	}
}

func TestInjectionEtValidation(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	cases := map[string]func(url.Values){
		"nom manquant":           func(v url.Values) { v.Del("nom") },
		"email invalide":         func(v url.Values) { v.Set("email", "pas-un-mail") },
		"injection d'en-tête":    func(v url.Values) { v.Set("nom", "x\r\nBcc: a@b.c") },
		"injection via l'e-mail": func(v url.Values) { v.Set("email", "a@b.c\r\nBcc: x@y.z") },
		"balise dans le prénom":  func(v url.Values) { v.Set("prenom", "<script>alert(1)</script>") },
		"lien dans la société":   func(v url.Values) { v.Set("societe", "https://spam.example") },
		"inversion du texte":     func(v url.Values) { v.Set("message", "Bonjour ‮gnp.exe ceci est un test") },
		"caractère invisible":    func(v url.Values) { v.Set("nom", "Mau​gis") },
		"message trop court":     func(v url.Values) { v.Set("message", "court") },
		"trop de liens":          func(v url.Values) { v.Set("message", strings.Repeat("https://spam.example ", 4)) },
	}
	for name, mod := range cases {
		v := valid()
		mod(v)
		expect(t, name, v, http.StatusBadRequest)
	}

	ok := valid()
	ok.Set("message", "Bonjour 👩‍💻, voici mon site : https://exemple.fr\nÀ bientôt !")
	expect(t, "message valide (émoji, lien, retour à la ligne) sans SMTP", ok, http.StatusServiceUnavailable)
}

func TestJeton(t *testing.T) {
	t.Setenv("SMTP_HOST", "")

	v := valid()
	v.Del("token")
	expect(t, "sans jeton", v, http.StatusBadRequest)

	v = valid()
	v.Set("token", newToken(time.Now()))
	expect(t, "envoi trop rapide", v, http.StatusBadRequest)

	v = valid()
	v.Set("token", newToken(time.Now().Add(-3*time.Hour)))
	expect(t, "jeton expiré", v, http.StatusBadRequest)

	v = valid()
	ts := strconv.FormatInt(time.Now().Add(-time.Minute).UnixMilli(), 10)
	v.Set("token", ts+".signature-inventee")
	expect(t, "jeton falsifié", v, http.StatusBadRequest)

	// Le même jeton ne sert qu'une fois
	resetAll()
	v = valid()
	post(t, v, "")
	v.Set("message", "Un autre message, avec le même jeton.")
	if rec := post(t, v, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("jeton réutilisé : code %d, attendu 400", rec.Code)
	}
}

func TestSpam(t *testing.T) {
	t.Setenv("SMTP_HOST", "")

	// Doublon : même e-mail + même message
	resetAll()
	post(t, valid(), "")
	if rec := post(t, valid(), ""); rec.Code != http.StatusConflict {
		t.Errorf("doublon : code %d, attendu 409", rec.Code)
	}

	// 3 envois max par adresse e-mail
	resetAll()
	codes := []int{}
	for i := 0; i < 4; i++ {
		v := valid()
		v.Set("message", "Message numéro "+strconv.Itoa(i))
		codes = append(codes, post(t, v, "").Code)
	}
	if codes[3] != http.StatusTooManyRequests {
		t.Errorf("limite par e-mail : %v", codes)
	}

	// 5 envois max par IP
	resetAll()
	codes = codes[:0]
	for i := 0; i < 6; i++ {
		v := valid()
		v.Set("email", "visiteur"+strconv.Itoa(i)+"@example.com")
		codes = append(codes, post(t, v, "").Code)
	}
	if codes[5] != http.StatusTooManyRequests {
		t.Errorf("limite par IP : %v", codes)
	}

	// Honeypot et autre site
	resetAll()
	hp := valid()
	hp.Set("website", "spam")
	if rec := post(t, hp, ""); rec.Code != http.StatusOK {
		t.Errorf("honeypot : code %d, attendu 200 (faux succès)", rec.Code)
	}
	if rec := post(t, valid(), "https://evil.example"); rec.Code != http.StatusForbidden {
		t.Errorf("autre origine : code %d, attendu 403", rec.Code)
	}
}

func TestMessage(t *testing.T) {
	c := config{user: "moi@example.com", to: "moi@example.com"}
	b, err := buildMessage(c, form{Nom: "Dupont", Prenom: "Élise", Email: "elise@example.com", Message: "Ligne 1\r\nLigne 2"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"Reply-To:", "Subject: =?utf-8?q?", "Content-Type: text/plain", "Ligne 1\r\nLigne 2"} {
		if !strings.Contains(s, want) {
			t.Errorf("message sans %q :\n%s", want, s)
		}
	}
	if strings.Contains(s, "\r\r\n") {
		t.Error("fins de ligne doublées")
	}
}

func TestSecurityHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	SecurityHeaders(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy",
		"Strict-Transport-Security", "Cross-Origin-Opener-Policy", "Permissions-Policy"} {
		if rec.Header().Get(h) == "" {
			t.Errorf("en-tête %s absent", h)
		}
	}
}
