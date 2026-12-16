package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestXForwardedForNonFalsifiable(t *testing.T) {
	t.Setenv("TRUST_PROXY", "1")
	r := httptest.NewRequest(http.MethodPost, "/api/contact", nil)
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.7") // 1.2.3.4 inventé par le visiteur
	if got := clientIP(r); got != "203.0.113.7" {
		t.Errorf("clientIP = %q, attendu l'IP ajoutée par l'hébergeur", got)
	}
}

func TestIPv6ParPrefixe(t *testing.T) {
	a := httptest.NewRequest(http.MethodPost, "/", nil)
	a.RemoteAddr = "[2001:db8:1:2::1]:1234"
	b := httptest.NewRequest(http.MethodPost, "/", nil)
	b.RemoteAddr = "[2001:db8:1:2:ffff::9]:1234"
	if clientIP(a) != clientIP(b) {
		t.Errorf("deux IPv6 du même /64 : %q ≠ %q", clientIP(a), clientIP(b))
	}
}

func TestFormatEtOrigine(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	resetAll()

	req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/contact", strings.NewReader(`{"nom":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	ContactHandler(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("JSON : code %d, attendu 415", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/contact", strings.NewReader(valid().Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	ContactHandler(rec, req)
	if rec.Code != http.StatusSeeOther { // sans Accept JSON : redirection ?contact=error
		t.Errorf("cross-site : code %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Location"), "contact=error") {
		t.Errorf("cross-site accepté : %s", rec.Header().Get("Location"))
	}
}

func TestEmailsExotiquesRefuses(t *testing.T) {
	for _, e := range []string{`"a b"@exemple.fr`, "a@[192.168.0.1]", "a(commentaire)@exemple.fr", "a@exemple"} {
		if validEmail(e) {
			t.Errorf("%q accepté", e)
		}
	}
	if !validEmail("prenom.nom+tag@exemple.fr") {
		t.Error("adresse normale refusée")
	}
}

func TestMemoirePlafonnee(t *testing.T) {
	l := newLimiter(1, time.Hour)
	now := time.Now()
	for i := 0; i < maxKeys; i++ {
		l.allow("ip"+strconv.Itoa(i), now)
	}
	if l.allow("encore-une", now) {
		t.Error("la table des limites dépasse son plafond")
	}
	if !l.allow("plus-tard", now.Add(2*time.Hour)) { // les anciennes entrées ont expiré
		t.Error("la table ne se vide pas")
	}

	m := newMemory()
	for i := 0; i < maxKeys; i++ {
		m.add("k"+strconv.Itoa(i), now, time.Minute)
	}
	if m.add("encore", now, time.Minute) {
		t.Error("la mémoire dépasse son plafond")
	}
	if !m.add("plus-tard", now.Add(2*time.Minute), time.Minute) {
		t.Error("la mémoire ne se vide pas")
	}
}
