// Loaded in <head> so a forced theme applies before first paint.
const savedTheme = localStorage.getItem("theme");
if (savedTheme) document.documentElement.dataset.theme = savedTheme;
