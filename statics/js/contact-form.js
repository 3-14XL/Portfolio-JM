// Formulaire de contact : envoi sans recharger la page (POST /api/contact, voir server/contact.go).
// Avant l'envoi, la page demande au serveur un jeton signé (GET /api/contact) :
// sans ce jeton, ou si le formulaire est envoyé moins de 3 s après son obtention, le serveur refuse.

document.addEventListener("DOMContentLoaded", () => {
    const form = document.getElementById("contact-form");
    if (!form) return;

    const status = document.getElementById("contact-status");
    const button = form.querySelector('button[type="submit"]');
    const tokenInput = form.querySelector('input[name="token"]');

    // Les messages s'affichent avec textContent : même un texte piégé ne serait jamais interprété comme du HTML.
    const showStatus = (text, ok) => {
        status.textContent = text;
        status.classList.toggle("is-success", ok);
        status.classList.toggle("is-error", !ok);
    };

    // Jeton anti-robot : un nouveau à chaque tentative (le serveur n'accepte chaque jeton qu'une fois)
    const refreshToken = async () => {
        try {
            const res = await fetch(form.action, { headers: { Accept: "application/json" }, cache: "no-store" });
            const data = await res.json();
            tokenInput.value = data.token || "";
        } catch (_) {
            tokenInput.value = "";
        }
    };
    refreshToken();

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
            if (!tokenInput.value) await refreshToken();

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
            await refreshToken();
            button.disabled = false;
        }
    });
});
