import { Moon, Sun } from "lucide-react";
import { createContext, useContext, useLayoutEffect, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";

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

export function ThemeButton({ className }: { className?: string } = {}) {
  const toggle = useContext(ThemeContext);
  return <Button variant="ghost" size="icon" onClick={toggle} className={className} aria-label="切换主题" title="切换主题">
    <Moon size={17} className="[display:var(--hp-theme-moon)]" aria-hidden="true" />
    <Sun size={17} className="[display:var(--hp-theme-sun)]" aria-hidden="true" />
  </Button>;
}
