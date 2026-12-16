package server

import "net/http"

// contentSecurityPolicy : tout est interdit par défaut (default-src 'none'), puis seules les sources
// réellement utilisées par le portfolio sont autorisées : le site lui-même, Font Awesome (cdnjs)
// et les polices Google. Même si du code arrivait à s'insérer dans la page, le navigateur refuserait
// de l'exécuter (pas de script inline, pas de script externe).
const contentSecurityPolicy = "default-src 'none'; " +
	"script-src 'self'; " +
	"style-src 'self' https://cdnjs.cloudflare.com https://fonts.googleapis.com; " +
	"font-src 'self' https://cdnjs.cloudflare.com https://fonts.gstatic.com; " +
	"img-src 'self' data:; " +
	"connect-src 'self'; " +
	"manifest-src 'self'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'; " +
	"base-uri 'none'; " +
	"object-src 'none'"

// SecurityHeaders ajoute les en-têtes de sécurité à toutes les réponses du site.
// En production sur Vercel, les mêmes en-têtes doivent figurer dans vercel.json (voir vercel.headers.json) :
// les fichiers statiques n'y passent pas par ce code Go.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")                  // pas de devinette du type de fichier
		h.Set("X-Frame-Options", "DENY")                            // le site ne peut pas être affiché dans un cadre (clickjacking)
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin") // n'envoie pas l'adresse complète des pages aux autres sites
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), browsing-topics=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")   // une page ouverte depuis un autre site ne peut pas piloter celle-ci
		h.Set("Cross-Origin-Resource-Policy", "same-origin") // les autres sites ne peuvent pas intégrer nos fichiers
		// HTTPS obligatoire pendant 2 ans une fois le site visité en HTTPS (ignoré par les navigateurs en HTTP local).
		h.Set("Strict-Transport-Security", "max-age=63072000")
		next.ServeHTTP(w, r)
	})
}
