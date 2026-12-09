(() => {
  try {
    const theme = window.localStorage.getItem("half-pi.theme");
    if (theme === "light" || theme === "dark") {
      document.documentElement.dataset.theme = theme;
    }
  } catch {
    // CSS uses the system preference when storage is unavailable.
  }
})();
