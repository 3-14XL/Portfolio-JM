// Applique le bon thème avant l'affichage : évite un flash clair pour les systèmes en mode sombre.
// (Fichier séparé plutôt que <script> dans la page : la politique de sécurité CSP bloque les scripts inline.)
document.documentElement.dataset.theme =
    window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
