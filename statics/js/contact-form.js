// Formulaire de contact : envoi sans recharger la page (POST /api/contact, voir contact/contact.go).
// Sans JavaScript, le formulaire s'envoie normalement et le serveur revient sur la page avec ?contact=ok|error.

document.addEventListener("DOMContentLoaded", () => {
    const form = document.getElementById("contact-form");
    if (!form) return;

    const status = document.getElementById("contact-status");
    const button = form.querySelector('button[type="submit"]');

    const showStatus = (text, ok) => {
        status.textContent = text;
        status.classList.toggle("is-success", ok);
        status.classList.toggle("is-error", !ok);
    };

    // Retour d'un envoi sans JavaScript (redirection du serveur)
    const result = new URLSearchParams(window.location.search).get("contact");
    if (result === "ok") showStatus("Merci, ton message a bien été envoyé !", true);
    if (result === "error") showStatus("Le message n'a pas pu être envoyé. Vérifie les champs et réessaie.", false);

    form.addEventListener("submit", async (event) => {
        event.preventDefault();

        // Validation du navigateur (champs obligatoires, format de l'e-mail…)
        if (!form.checkValidity()) {
            form.reportValidity();
            return;
        }

        button.disabled = true;
        showStatus("Envoi en cours…", true);

        try {
            const res = await fetch(form.action, {
                method: "POST",
                headers: { Accept: "application/json" },
                body: new URLSearchParams(new FormData(form))
            });
            const data = await res.json().catch(() => ({}));

            if (res.ok && data.ok) {
                form.reset();
                showStatus("Merci, ton message a bien été envoyé !", true);
            } else {
                showStatus(data.error || "Le message n'a pas pu être envoyé, réessaie plus tard.", false);
            }

        } catch (_) {
            showStatus("Connexion impossible, vérifie ta connexion et réessaie.", false);

        } finally {
            button.disabled = false;
        }
    });
});
