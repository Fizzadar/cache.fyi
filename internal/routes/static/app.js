(() => {
    const root = document.documentElement;

    const themeName = document.querySelector("[data-theme-name]");
    const showTheme = () => { themeName.textContent = root.dataset.theme || "auto"; };
    showTheme();
    document.querySelector("[data-theme-toggle]").addEventListener("click", () => {
        const next = { "": "light", light: "dark", dark: "" }[root.dataset.theme || ""];
        if (next) {
            root.dataset.theme = next;
            localStorage.setItem("theme", next);
        } else {
            delete root.dataset.theme;
            localStorage.removeItem("theme");
        }
        showTheme();
    });

    document.querySelector("[data-menu]").addEventListener("click", () => document.body.classList.toggle("menu"));
    document.querySelector("main").addEventListener("click", () => document.body.classList.remove("menu"));

    // Highlight the current pinned page.
    document.querySelectorAll("#sidebar [data-path]").forEach((a) => {
        if (a.pathname === location.pathname) a.classList.add("on");
    });

    // Search / jump palette.
    const palette = document.getElementById("palette");
    const input = palette.querySelector("input");
    const items = [...palette.querySelectorAll("li")];
    let selected = -1;
    const visible = () => items.filter((li) => !li.hidden);
    const select = (n) => {
        const shown = visible();
        selected = Math.max(-1, Math.min(n, shown.length - 1));
        items.forEach((li) => li.classList.remove("on"));
        shown[selected]?.classList.add("on");
        shown[selected]?.scrollIntoView({ block: "nearest" });
    };
    const filter = () => {
        const words = input.value.toLowerCase().split(/\s+/).filter(Boolean);
        items.forEach((li) => { li.hidden = !words.every((w) => li.textContent.toLowerCase().includes(w)); });
        select(words.length ? 0 : -1);
    };
    const open = () => {
        document.body.classList.remove("menu");
        input.value = "";
        palette.showModal();
        filter();
    };
    document.querySelectorAll("[data-palette]").forEach((b) => b.addEventListener("click", open));
    input.addEventListener("input", filter);
    input.addEventListener("keydown", (e) => {
        if (e.key === "ArrowDown") { e.preventDefault(); select(selected + 1); }
        if (e.key === "ArrowUp") { e.preventDefault(); select(selected - 1); }
        if (e.key === "Enter" && selected >= 0) {
            e.preventDefault();
            visible()[selected].querySelector("a").click();
        }
    });
    palette.addEventListener("click", (e) => { if (e.target === palette) palette.close(); });

    document.addEventListener("keydown", (e) => {
        if ((e.metaKey || e.ctrlKey) && e.key === "k") {
            e.preventDefault();
            palette.open ? palette.close() : open();
            return;
        }
        if (e.metaKey || e.ctrlKey || e.altKey || palette.open || e.target.closest("input, textarea, select")) return;
        if (e.key === "/") { e.preventDefault(); open(); }
        if (e.key === "e") {
            const edit = document.querySelector("[data-edit-toggle]");
            if (edit) { e.preventDefault(); edit.click(); }
        }
    });

    document.querySelectorAll("form[data-confirm]").forEach((form) => {
        form.addEventListener("submit", (e) => { if (!confirm(form.dataset.confirm)) e.preventDefault(); });
    });

    // Copy buttons on code blocks.
    document.querySelectorAll(".prose pre, pre.pre").forEach((pre) => {
        const wrapper = document.createElement("div");
        wrapper.className = "pre-wrapper";
        pre.replaceWith(wrapper);
        const button = document.createElement("button");
        button.type = "button";
        button.className = "copy";
        button.textContent = "copy";
        button.addEventListener("click", async () => {
            try {
                await navigator.clipboard.writeText(pre.textContent);
                button.textContent = "copied!";
            } catch (err) {
                console.error("Failed to copy:", err);
                button.textContent = "error";
            }
            setTimeout(() => { button.textContent = "copy"; }, 1500);
        });
        wrapper.append(pre, button);
    });
})();
