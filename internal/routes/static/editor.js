(() => {
    const view = document.getElementById("content-view");
    const form = document.getElementById("content-edit");
    const host = document.getElementById("editor");

    // Theme colours are CSS variables, so the editor follows light/dark with the rest.
    const colors = {
        bgPrimary: "var(--card)", bgSecondary: "var(--card)", text: "var(--ink)",
        h1: "var(--accent)", h2: "var(--accent)", h3: "var(--accent)",
        strong: "var(--ink)", em: "var(--ink)", link: "var(--accent)",
        code: "var(--ink)", codeBg: "var(--side)", blockquote: "var(--muted)", hr: "var(--muted)",
        syntaxMarker: "var(--muted)", cursor: "var(--accent)", selection: "var(--soft)",
        listMarker: "var(--accent)",
    };
    const [editor] = new OverType(host, {
        theme: { name: "cache", colors },
        textareaProps: { name: "content" },
    });
    editor.setValue(host.dataset.content);

    const toggle = document.querySelector("[data-edit-toggle]");
    toggle?.addEventListener("click", () => {
        const editing = form.hidden;
        form.hidden = !editing;
        view.hidden = editing;
        toggle.firstChild.textContent = editing ? "View " : "Edit ";
    });
})();
