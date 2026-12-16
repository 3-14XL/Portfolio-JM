// Package server : formulaire de contact du portfolio, envoyé par e-mail.
//
//	GET  /api/contact   → jeton anti-robot à joindre au formulaire ({"token": "..."})
//	POST /api/contact   (champs : nom, prenom, email, societe, message, token)
//
// Protections :
//
// Contre l'injection
//   - mail en texte brut uniquement : rien n'est interprété ni exécuté à l'ouverture
//   - champs d'une ligne sans retour à la ligne ni caractère de contrôle → pas d'en-têtes ajoutés au mail
//   - caractères invisibles et d'inversion du sens du texte refusés (texte trompeur)
//   - côté page, les messages s'affichent avec textContent : jamais interprétés comme du HTML
//
// Contre le spam
//   - jeton signé (HMAC) obtenu par JavaScript : formulaire rempli en moins de 3 s, jeton falsifié,
//     expiré (2 h) ou déjà utilisé → refusé
//   - champ piège invisible (« honeypot »)
//   - limites : 5 envois / 10 min par IP, 3 / heure par adresse e-mail, 30 / heure au total
//   - même message envoyé deux fois en une heure → refusé
//   - liens limités (3 dans le message, aucun dans le nom, le prénom ou la société)
//
// Transport
//   - POST/GET uniquement, corps limité à 16 Kio, formulaire encodé (urlencoded) uniquement
//   - requêtes venant d'un autre site refusées (en-têtes Origin et Sec-Fetch-Site)
//   - IP lue dans le dernier élément de X-Forwarded-For (celui ajouté par l'hébergeur, non falsifiable),
//     IPv6 regroupées par /64 (un seul abonné = une seule limite)
//   - mémoire des limites plafonnée : impossible de saturer le serveur en multipliant les IP
//   - SMTP chiffré uniquement (TLS 465 ou STARTTLS obligatoire), certificat vérifié, TLS 1.2 minimum
//
// Variables d'environnement :
//
//	SMTP_HOST, SMTP_PORT (587 par défaut ou 465), SMTP_USER, SMTP_PASS
//	CONTACT_TO      adresse qui reçoit les messages (par défaut : SMTP_USER)
//	CONTACT_SECRET  clé de signature des jetons, 32 caractères minimum (ex. : openssl rand -base64 32).
//	                Obligatoire en production : sans elle, chaque instance (Vercel…) a sa propre clé
//	                et les jetons émis par une instance sont refusés par les autres.
//	TRUST_PROXY=1   derrière un hébergeur (Vercel…) : IP réelle lue dans X-Forwarded-For
package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxBody      = 16 << 10        // taille maximale de la requête
	minFillTime  = 3 * time.Second // un humain met plus de 3 s à remplir le formulaire
	tokenMaxAge  = 2 * time.Hour   // durée de validité d'un jeton
	dupWindow    = time.Hour       // un message identique est refusé pendant 1 h
	maxLinks     = 3               // liens autorisés dans le message
	smtpTimeout  = 15 * time.Second
	redirectPage = "/"
	minSecretLen = 32
	maxKeys      = 10000 // entrées maximales par table (limites, doublons, jetons)
)

var (
	perIP    = newLimiter(5, 10*time.Minute) // 5 envois / 10 min par IP
	perEmail = newLimiter(3, time.Hour)      // 3 envois / heure par adresse e-mail
	global   = newLimiter(30, time.Hour)     // 30 envois / heure au total (protège ta boîte et ton quota Gmail)
	seen     = newMemory()                   // messages déjà reçus (doublons)
	used     = newMemory()                   // jetons déjà utilisés
	secret   = loadSecret()
)

/* ---------- Point d'entrée HTTP ---------- */

type form struct {
	Nom, Prenom, Email, Societe, Message string
}

// ContactHandler traite /api/contact : GET donne un jeton, POST envoie le message.
// Réponse JSON si la page l'appelle en JavaScript (Accept: application/json),
// sinon redirection vers la page avec ?contact=ok ou ?contact=error.
func ContactHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": newToken(time.Now())})
		return
	case http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, POST")
		reply(w, r, http.StatusMethodNotAllowed, "Méthode non autorisée.")
		return
	}

	if !sameOrigin(r) {
		reply(w, r, http.StatusForbidden, "Requête refusée.")
		return
	}

	// Seul le format envoyé par le formulaire (et par contact-form.js) est accepté.
	if ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || ct != "application/x-www-form-urlencoded" {
		reply(w, r, http.StatusUnsupportedMediaType, "Format de requête non pris en charge.")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		reply(w, r, http.StatusRequestEntityTooLarge, "Message trop long.")
		return
	}

	// Champ piège : invisible pour un humain, rempli par les robots → on fait semblant d'accepter.
	if r.PostFormValue("website") != "" {
		reply(w, r, http.StatusOK, "")
		return
	}

	now := time.Now()
	token := r.PostFormValue("token")
	if err := checkToken(token, now); err != nil {
		reply(w, r, http.StatusBadRequest, err.Error())
		return
	}

	if !perIP.allow(clientIP(r), now) {
		reply(w, r, http.StatusTooManyRequests, "Trop d'envois, réessaie dans quelques minutes.")
		return
	}

	f := form{
		Nom:     strings.TrimSpace(r.PostFormValue("nom")),
		Prenom:  strings.TrimSpace(r.PostFormValue("prenom")),
		Email:   strings.TrimSpace(r.PostFormValue("email")),
		Societe: strings.TrimSpace(r.PostFormValue("societe")),
		Message: strings.TrimSpace(r.PostFormValue("message")),
	}
	if msg := validate(f); msg != "" {
		reply(w, r, http.StatusBadRequest, msg)
		return
	}

	// Le jeton ne sert qu'une fois (après la validation : une faute de frappe ne le « brûle » pas).
	if !used.add(token, now, tokenMaxAge) {
		reply(w, r, http.StatusBadRequest, "Ce formulaire a déjà été envoyé, recharge la page.")
		return
	}

	fingerprint := hash(strings.ToLower(f.Email) + "\n" + f.Message)
	switch {
	case !perEmail.allow(strings.ToLower(f.Email), now):
		reply(w, r, http.StatusTooManyRequests, "Trop de messages envoyés depuis cette adresse, réessaie plus tard.")
		return
	case !seen.add(fingerprint, now, dupWindow):
		reply(w, r, http.StatusConflict, "Ce message a déjà été envoyé.")
		return
	case !global.allow("", now):
		reply(w, r, http.StatusServiceUnavailable, "Trop de messages en ce moment, réessaie dans une heure.")
		return
	}

	cfg, err := loadConfig()
	if err != nil {
		log.Printf("contact : %v", err)
		reply(w, r, http.StatusServiceUnavailable, "L'envoi de messages n'est pas configuré.")
		return
	}

	if err := send(cfg, f); err != nil {
		log.Printf("contact : envoi SMTP : %v", err) // le détail reste dans les logs, pas dans la réponse
		seen.remove(fingerprint)                     // l'envoi a échoué : le visiteur peut réessayer
		reply(w, r, http.StatusBadGateway, "Le message n'a pas pu être envoyé, réessaie plus tard.")
		return
	}

	reply(w, r, http.StatusOK, "")
}

func reply(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": status == http.StatusOK, "error": msg})
		return
	}

	result := "ok"
	if status != http.StatusOK {
		result = "error"
	}
	http.Redirect(w, r, redirectPage+"?contact="+result+"#contact", http.StatusSeeOther)
}

/* ---------- Jeton anti-robot ---------- */

// Le jeton contient l'heure à laquelle la page l'a demandé, signée avec une clé secrète :
// un robot ne peut ni l'inventer, ni modifier l'heure pour contourner le délai minimum.

func loadSecret() []byte {
	if s := os.Getenv("CONTACT_SECRET"); s != "" {
		if len(s) < minSecretLen {
			log.Printf("contact : ATTENTION, CONTACT_SECRET fait moins de %d caractères : génère-en une avec « openssl rand -base64 32 »", minSecretLen)
		}
		return []byte(s)
	}
	if os.Getenv("VERCEL") != "" {
		log.Print("contact : ATTENTION, CONTACT_SECRET n'est pas défini : les jetons ne fonctionneront pas d'une instance à l'autre")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		log.Fatalf("contact : génération de la clé : %v", err)
	}
	return b
}

func sign(payload string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func newToken(now time.Time) string {
	ts := strconv.FormatInt(now.UnixMilli(), 10)
	return ts + "." + sign(ts)
}

func checkToken(token string, now time.Time) error {
	invalid := errors.New("Formulaire expiré ou invalide : recharge la page et réessaie (JavaScript doit être activé).")

	ts, sig, ok := strings.Cut(token, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(sign(ts))) {
		return invalid
	}
	ms, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return invalid
	}
	age := now.Sub(time.UnixMilli(ms))
	switch {
	case age < minFillTime:
		return errors.New("Envoi trop rapide, réessaie dans quelques secondes.")
	case age > tokenMaxAge:
		return invalid
	}
	return nil
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

/* ---------- Validation ---------- */

func validate(f form) string {
	switch {
	case !line(f.Nom, 1, 100) || hasLink(f.Nom):
		return "Le nom est obligatoire (100 caractères maximum, sans lien)."
	case !line(f.Prenom, 1, 100) || hasLink(f.Prenom):
		return "Le prénom est obligatoire (100 caractères maximum, sans lien)."
	case !validEmail(f.Email):
		return "L'adresse e-mail n'est pas valide."
	case !line(f.Societe, 0, 150) || hasLink(f.Societe):
		return "Le nom de la société est invalide (150 caractères maximum, sans lien)."
	case !text(f.Message, 10, 5000):
		return "Le message doit faire entre 10 et 5 000 caractères, sans caractère spécial invisible."
	case countLinks(f.Message) > maxLinks:
		return fmt.Sprintf("Le message contient trop de liens (%d maximum).", maxLinks)
	}
	return ""
}

// forbidden : caractères de contrôle et caractères invisibles ou d'inversion du sens du texte
// (U+200B…U+200F, U+202A…U+202E, U+2060…U+2069, U+FEFF), utilisés pour cacher ou maquiller du texte.
func forbidden(c rune, allowNewlines bool) bool {
	if allowNewlines && (c == '\n' || c == '\r' || c == '\t' || c == '‍') { // ‍ : assemble les émojis composés (👩‍💻)
		return false
	}
	return unicode.IsControl(c) || unicode.Is(unicode.Cf, c)
}

// line : texte d'une seule ligne (empêche l'injection d'en-têtes dans le mail).
func line(s string, min, max int) bool {
	return checkRunes(s, min, max, false)
}

// text : texte sur plusieurs lignes (le message).
func text(s string, min, max int) bool {
	return checkRunes(s, min, max, true)
}

func checkRunes(s string, min, max int, allowNewlines bool) bool {
	n := utf8.RuneCountInString(s)
	if n < min || n > max || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if forbidden(c, allowNewlines) {
			return false
		}
	}
	return true
}

func countLinks(s string) int {
	l := strings.ToLower(s)
	return strings.Count(l, "http://") + strings.Count(l, "https://") + strings.Count(l, "www.")
}

func hasLink(s string) bool {
	return countLinks(s) > 0 || strings.ContainsAny(s, "<>")
}

func validEmail(s string) bool {
	if !line(s, 3, 254) {
		return false
	}
	if strings.ContainsAny(s, "\"[]()<>,;:\\ ") { // pas de guillemets, d'adresse IP littérale ni de commentaire
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && strings.Contains(s[strings.LastIndex(s, "@")+1:], ".")
}

/* ---------- Origine et IP ---------- */

// sameOrigin refuse les formulaires postés depuis un autre site (protection CSRF).
func sameOrigin(r *http.Request) bool {
	// Navigateurs récents : en-tête posé par le navigateur lui-même, impossible à modifier en JavaScript.
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default: // same-site (autre sous-domaine) ou cross-site
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // anciens navigateurs : le jeton signé protège quand même
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// clientIP renvoie la clé utilisée pour limiter les envois.
//
// Derrière un hébergeur (TRUST_PROXY=1), c'est le DERNIER élément de X-Forwarded-For qui compte :
// c'est celui que l'hébergeur ajoute lui-même. Le premier est fourni par le visiteur
// (un robot pourrait en inventer un nouveau à chaque envoi et contourner la limite par IP).
func clientIP(r *http.Request) string {
	if os.Getenv("TRUST_PROXY") == "1" {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			parts := strings.Split(fwd, ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ipKey(ip)
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ipKey(ip)
	}
	return host
}

// ipKey : une IPv4 telle quelle ; une IPv6 réduite à son préfixe /64, car un seul abonné
// dispose en général de milliards d'adresses dans ce bloc.
func ipKey(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

/* ---------- Limites d'envoi et mémoire des doublons ---------- */

type limiter struct {
	mu        sync.Mutex
	hits      map[string][]time.Time
	max       int
	window    time.Duration
	lastSweep time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{hits: map[string][]time.Time{}, max: max, window: window}
}

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	recent := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			recent = append(recent, t)
		}
	}
	if len(recent) >= l.max {
		l.hits[key] = recent
		return false
	}
	if len(recent) == 0 {
		delete(l.hits, key)
		// Nouvelle clé : la table ne doit pas grossir indéfiniment (attaque depuis de nombreuses IP).
		if len(l.hits) >= maxKeys {
			l.sweep(now)
			if len(l.hits) >= maxKeys {
				return false // table pleine de clés encore actives : on refuse plutôt que de saturer la mémoire
			}
		}
	}
	l.hits[key] = append(recent, now)
	return true
}

// sweep retire les clés expirées, au plus une fois par seconde (évite un parcours complet à chaque requête).
func (l *limiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < time.Second {
		return
	}
	l.lastSweep = now
	for k, v := range l.hits {
		if len(v) == 0 || now.Sub(v[len(v)-1]) >= l.window {
			delete(l.hits, k)
		}
	}
}

func (l *limiter) reset() {
	l.mu.Lock()
	l.hits = map[string][]time.Time{}
	l.mu.Unlock()
}

// memory retient des clés pendant une durée donnée (doublons, jetons utilisés).
type memory struct {
	mu        sync.Mutex
	keys      map[string]time.Time // clé → date d'expiration
	lastSweep time.Time
}

func newMemory() *memory { return &memory{keys: map[string]time.Time{}} }

// add renvoie false si la clé est déjà connue et pas encore expirée.
func (m *memory) add(key string, now time.Time, ttl time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if exp, ok := m.keys[key]; ok && now.Before(exp) {
		return false
	}
	if _, ok := m.keys[key]; !ok && len(m.keys) >= maxKeys {
		if now.Sub(m.lastSweep) >= time.Second {
			m.lastSweep = now
			for k, exp := range m.keys {
				if !now.Before(exp) {
					delete(m.keys, k)
				}
			}
		}
		if len(m.keys) >= maxKeys {
			return false // mémoire pleine : on refuse plutôt que de grossir sans limite
		}
	}
	m.keys[key] = now.Add(ttl)
	return true
}

func (m *memory) remove(key string) {
	m.mu.Lock()
	delete(m.keys, key)
	m.mu.Unlock()
}

func (m *memory) reset() {
	m.mu.Lock()
	m.keys = map[string]time.Time{}
	m.mu.Unlock()
}

/* ---------- Envoi SMTP chiffré ---------- */

type config struct{ host, port, user, pass, to string }

func loadConfig() (config, error) {
	c := config{
		host: os.Getenv("SMTP_HOST"),
		port: os.Getenv("SMTP_PORT"),
		user: os.Getenv("SMTP_USER"),
		pass: os.Getenv("SMTP_PASS"),
		to:   os.Getenv("CONTACT_TO"),
	}
	if c.port == "" {
		c.port = "587"
	}
	if c.to == "" {
		c.to = c.user
	}
	if c.host == "" || c.user == "" || c.pass == "" || c.to == "" {
		return c, errors.New("SMTP_HOST, SMTP_USER et SMTP_PASS doivent être définis")
	}
	return c, nil
}

func send(c config, f form) error {
	msg, err := buildMessage(c, f)
	if err != nil {
		return err
	}

	addr := net.JoinHostPort(c.host, c.port)
	tlsCfg := &tls.Config{ServerName: c.host, MinVersion: tls.VersionTLS12}
	dialer := &net.Dialer{Timeout: smtpTimeout}

	var conn net.Conn
	if c.port == "465" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg) // TLS dès la connexion
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(smtpTimeout))

	client, err := smtp.NewClient(conn, c.host)
	if err != nil {
		return err
	}
	defer client.Close()

	if c.port != "465" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("le serveur ne propose pas STARTTLS : envoi non chiffré refusé")
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return err
		}
	}

	if err := client.Auth(smtp.PlainAuth("", c.user, c.pass, c.host)); err != nil {
		return err
	}
	if err := client.Mail(c.user); err != nil {
		return err
	}
	if err := client.Rcpt(c.to); err != nil {
		return err
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(msg); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// buildMessage écrit un e-mail texte brut (aucun HTML : rien ne peut être exécuté à l'ouverture).
func buildMessage(c config, f form) ([]byte, error) {
	from := mail.Address{Name: "Portfolio – formulaire de contact", Address: c.user}
	replyTo := mail.Address{Name: f.Prenom + " " + f.Nom, Address: f.Email} // « Répondre » écrit au visiteur
	subject := mime.QEncoding.Encode("utf-8", "Contact portfolio : "+f.Prenom+" "+f.Nom)

	societe := f.Societe
	if societe == "" {
		societe = "—"
	}

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", from.String())
	fmt.Fprintf(&buf, "To: %s\r\n", c.to)
	fmt.Fprintf(&buf, "Reply-To: %s\r\n", replyTo.String())
	fmt.Fprintf(&buf, "Subject: %s\r\n", subject)
	fmt.Fprintf(&buf, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	buf.WriteString("MIME-Version: 1.0\r\n")
	buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	buf.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")

	qp := quotedprintable.NewWriter(&buf)
	body := fmt.Sprintf("Nom : %s\r\nPrénom : %s\r\nE-mail : %s\r\nSociété : %s\r\n\r\nMessage :\r\n%s\r\n",
		f.Nom, f.Prenom, f.Email, societe, normalizeNewlines(f.Message))
	if _, err := qp.Write([]byte(body)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// normalizeNewlines : fins de ligne au format des e-mails (\r\n), quelle que soit leur forme d'origine.
func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}
