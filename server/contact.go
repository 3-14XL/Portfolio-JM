// Package contact reçoit le formulaire de contact du portfolio et l'envoie par e-mail.
//
//	POST /api/contact   (champs : nom, prenom, email, societe, message)
//
// Sécurité :
//   - POST uniquement, corps limité à 16 Kio, requêtes d'un autre site refusées (en-tête Origin)
//   - validation serveur de tous les champs (longueurs, format de l'e-mail, pas de retour à la ligne
//     dans les champs d'une ligne → pas d'injection d'en-têtes dans le mail)
//   - champ piège invisible (« honeypot ») contre les robots + limite de 5 envois / 10 min par IP
//   - envoi SMTP chiffré uniquement (TLS direct sur le port 465 ou STARTTLS obligatoire sur 587),
//     certificat vérifié, TLS 1.2 minimum ; identifiants lus dans les variables d'environnement
//
// Variables d'environnement :
//
//	SMTP_HOST   serveur SMTP (ex. smtp.gmail.com)
//	SMTP_PORT   587 (STARTTLS, par défaut) ou 465 (TLS direct)
//	SMTP_USER   identifiant SMTP (ex. ton adresse Gmail)
//	SMTP_PASS   mot de passe SMTP (pour Gmail : un « mot de passe d'application »)
//	CONTACT_TO  adresse qui reçoit les messages (par défaut : SMTP_USER)
package server

import (
	"bytes"
	"crypto/tls"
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
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxBody      = 16 << 10         // taille maximale de la requête
	rateLimit    = 5                // envois autorisés par IP…
	rateWindow   = 10 * time.Minute // …sur cette durée
	smtpTimeout  = 15 * time.Second
	redirectPage = "/"
)

/* ---------- Point d'entrée HTTP ---------- */

type form struct {
	Nom, Prenom, Email, Societe, Message string
}

// Handler traite l'envoi du formulaire.
// Réponse JSON si le navigateur l'envoie en JavaScript (Accept: application/json),
// sinon redirection vers la page avec ?contact=ok ou ?contact=error (formulaire sans JS).
func ContactHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		reply(w, r, http.StatusMethodNotAllowed, "Méthode non autorisée.")
		return
	}
	if !sameOrigin(r) {
		reply(w, r, http.StatusForbidden, "Requête refusée.")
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

	if !allow(clientIP(r)) {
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

	cfg, err := loadConfig()
	if err != nil {
		log.Printf("contact : %v", err)
		reply(w, r, http.StatusServiceUnavailable, "L'envoi de messages n'est pas configuré.")
		return
	}

	if err := send(cfg, f); err != nil {
		log.Printf("contact : envoi SMTP : %v", err) // le détail reste dans les logs, pas dans la réponse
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

/* ---------- Validation ---------- */

func validate(f form) string {
	switch {
	case !line(f.Nom, 1, 100):
		return "Le nom est obligatoire (100 caractères maximum)."
	case !line(f.Prenom, 1, 100):
		return "Le prénom est obligatoire (100 caractères maximum)."
	case !validEmail(f.Email):
		return "L'adresse e-mail n'est pas valide."
	case !line(f.Societe, 0, 150):
		return "Le nom de la société est trop long (150 caractères maximum)."
	case utf8.RuneCountInString(f.Message) < 10 || utf8.RuneCountInString(f.Message) > 5000:
		return "Le message doit faire entre 10 et 5 000 caractères."
	}
	return ""
}

// line : texte d'une seule ligne, sans caractère de contrôle (empêche l'injection d'en-têtes).
func line(s string, min, max int) bool {
	n := utf8.RuneCountInString(s)
	if n < min || n > max || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

func validEmail(s string) bool {
	if !line(s, 3, 254) {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && strings.Contains(s[strings.LastIndex(s, "@")+1:], ".")
}

/* ---------- Origine, IP et limite d'envois ---------- */

// sameOrigin refuse les formulaires postés depuis un autre site (protection CSRF).
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // anciens navigateurs : la limite d'envois et la validation s'appliquent quand même
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

func clientIP(r *http.Request) string {
	// Derrière un hébergeur (Vercel, proxy…), l'IP réelle est dans X-Forwarded-For.
	if os.Getenv("TRUST_PROXY") == "1" {
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			return strings.TrimSpace(strings.Split(fwd, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

var (
	rateMu sync.Mutex
	hits   = map[string][]time.Time{}
)

func allow(ip string) bool {
	rateMu.Lock()
	defer rateMu.Unlock()

	now := time.Now()
	recent := hits[ip][:0]
	for _, t := range hits[ip] {
		if now.Sub(t) < rateWindow {
			recent = append(recent, t)
		}
	}
	if len(recent) >= rateLimit {
		hits[ip] = recent
		return false
	}
	hits[ip] = append(recent, now)

	if len(hits) > 10000 { // évite que la table grossisse indéfiniment
		for k, v := range hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > rateWindow {
				delete(hits, k)
			}
		}
	}
	return true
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
