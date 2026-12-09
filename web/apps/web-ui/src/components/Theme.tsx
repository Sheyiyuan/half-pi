import { Moon, Sun } from "lucide-react";
import { createContext, useContext, useLayoutEffect, useState, type ReactNode } from "react";

const key = "half-pi.theme";
type Theme = "light" | "dark";
const ThemeContext = createContext<() => void>(() => {});

function storedTheme(): Theme | undefined {
  try {
    const theme = window.localStorage.getItem(key);
    if (theme === "light" || theme === "dark") return theme;
  } catch {
    // Storage can be disabled by the browser.
  }
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [theme, setTheme] = useState(storedTheme);
  useLayoutEffect(() => {
    if (theme) document.documentElement.dataset.theme = theme;
    else delete document.documentElement.dataset.theme;
  }, [theme]);

  function toggle() {
    const current = theme ?? (window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light");
    const next = current === "dark" ? "light" : "dark";
    setTheme(next);
    try { window.localStorage.setItem(key, next); } catch { /* 使用当前页面的主题偏好。 */ }
  }

  return <ThemeContext.Provider value={toggle}>{children}</ThemeContext.Provider>;
}

export function ThemeButton() {
  const toggle = useContext(ThemeContext);
  return <button type="button" onClick={toggle} className="icon-button theme-button" aria-label="切换主题" title="切换主题">
    <Moon className="theme-moon" aria-hidden="true" />
    <Sun className="theme-sun" aria-hidden="true" />
  </button>;
}
