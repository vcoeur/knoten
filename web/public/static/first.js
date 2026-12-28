// Runs before the page is drawn, so that it does not flash in the wrong theme. src/preferences.ts writes both values.
(() => {
  const theme = localStorage.getItem("knoten-theme");
  const isDark = theme === "dark" || (theme !== "light" && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.classList.toggle("dark", isDark);
  const language = localStorage.getItem("knoten-language") ?? navigator.language.slice(0, 2);
  document.documentElement.lang = language === "fr" ? "fr" : "en";
})();
