// Fonction Vercel : ce fichier devient automatiquement la route /api/contact.
package handler

import (
	"net/http"

	"github.com/3-14XL/Portfolio-JM/server"
)

// Contact est la fonction appelée par Vercel pour /api/contact.
// Son nom diffère de Handler (api/projects.go) : les deux fichiers sont dans le même package Go.
// GET donne un jeton anti-robot, POST envoie le message (voir server/contact.go).
func Contact(w http.ResponseWriter, r *http.Request) {
	server.ContactHandler(w, r)
}
