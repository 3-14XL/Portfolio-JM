// Hauteur du header fixe → variable CSS --header-h
// Le défilement doux et le décalage sous le header sont gérés en CSS
// (scroll-behavior + scroll-padding-top dans folio-styles.css) : les liens #ancre restent natifs.

const header = document.querySelector("header");

if (header) {
    const setHeaderHeight = () => {
        document.documentElement.style.setProperty("--header-h", `${header.offsetHeight}px`);
    };

    setHeaderHeight();

    // Se met à jour si le header change de taille (polices chargées, responsive, etc.)
    if ("ResizeObserver" in window) {
        new ResizeObserver(setHeaderHeight).observe(header);
    } else {
        window.addEventListener("resize", setHeaderHeight);
    }
}

// Skill items delay effect

document.addEventListener("DOMContentLoaded", () => {
    const skillItems = document.querySelectorAll(".skill-item");
    const START_DELAY = .3; // secondes d'attente entre l'entrée du premier élément à l'écran et le début de l'animation
    const STAGGER = .1;     // secondes entre deux éléments qui apparaissent ensemble (0.05 = rapide, 0.15 = lent)

    const observer = new IntersectionObserver((entries, observer) => {
        let rank = 0; // ordre d'apparition dans ce lot : l'échelonnement repart de zéro à chaque défilement
        entries.forEach((entry) => {
            if (entry.isIntersecting) {
                entry.target.style.setProperty("--delay", `${(START_DELAY + rank++ * STAGGER).toFixed(2)}s`);
                entry.target.classList.add("active"); // c'est cette classe qui lance l'animation (voir effects.css)
                observer.unobserve(entry.target);
            }
        });
    }, {
        threshold: .05
    });

    skillItems.forEach((item) => observer.observe(item));

    // Attribue le texte de la balise à l'attribut data-tag
    document.querySelectorAll('[data-tag="self"]').forEach(item => {
        item.setAttribute("data-tag", item.textContent.trim());
    });

    // (Supprimé : la rotation de .flip-inner, qui n'existe pas dans le HTML.
    //  L'animation CSS « flip » sur #tg-hint fait déjà tourner les faces.)
});

// Dark mode toggle
// - data-mode (sur le toggle) = le choix de l'utilisateur : light | auto | dark
// - data-theme (sur <html>)    = le thème réellement affiché : light | dark

document.addEventListener("DOMContentLoaded", () => {
    const toggle = document.querySelector(".toggle");
    if (!toggle) return;

    const root = document.documentElement;
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const MODES = ["light", "auto", "dark"];
    const zones = Array.from(toggle.querySelectorAll(".toggle-zone")); // dans l'ordre : light, auto, dark

    // localStorage peut être indisponible (stockage bloqué, certains modes privés) : le toggle doit marcher quand même.
    const store = {
        get: () => { try { return localStorage.getItem("prefers-color"); } catch (_) { return null; } },
        set: (v) => { try { localStorage.setItem("prefers-color", v); } catch (_) { /* rien */ } }
    };

    const applyTheme = (mode) => {
        const dark = mode === "dark" || (mode === "auto" && mq.matches);
        toggle.dataset.mode = mode;
        root.dataset.theme = dark ? "dark" : "light";

        // Un seul bouton « coché » et atteignable avec Tab (radiogroup)
        zones.forEach((zone) => {
            const on = zone.dataset.value === mode;
            zone.setAttribute("aria-checked", String(on));
            zone.tabIndex = on ? 0 : -1;
            if (on) {
                store.set(zone.dataset.value);
            }
        });
    };

    const saved = store.get();
    applyTheme(MODES.includes(saved) ? saved : "auto");

    // Clic : chaque tiers du toggle est un bouton
    zones.forEach((zone) => {
        zone.addEventListener("click", () => applyTheme(zone.dataset.value));
    });

    // Clavier : flèches, Début, Fin
    toggle.addEventListener("keydown", (e) => {
        let i = MODES.indexOf(toggle.dataset.mode);

        switch (e.key) {
            case "ArrowRight": case "ArrowDown": i = Math.min(MODES.length - 1, i + 1); break;
            case "ArrowLeft": case "ArrowUp": i = Math.max(0, i - 1); break;
            case "Home": i = 0; break;
            case "End": i = MODES.length - 1; break;
            default: return;
        }

        e.preventDefault();
        applyTheme(MODES[i]);
        zones[i].focus();
    });

    // Le système change de thème : on ne suit que si l'utilisateur est en auto
    mq.addEventListener("change", () => {
        if (toggle.dataset.mode === "auto") applyTheme("auto");
    });
});
