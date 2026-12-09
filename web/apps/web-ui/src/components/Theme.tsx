import { Moon, Sun } from "lucide-react";
import { createContext, useContext, useLayoutEffect, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";

const key = "half-pi.theme";
export type Theme = "system" | "light" | "dark";
const ThemeContext = createContext({
  theme: "system" as Theme,
  setTheme: (_next: Theme) => {},
  toggle: () => {},
});

export function useTheme() {
  return useContext(ThemeContext);
}

function storedTheme(): Theme {
  try {
    const theme = window.localStorage.getItem(key);
    if (theme === "light" || theme === "dark") return theme;
  } catch {
    // Storage can be disabled by the browser.
  }
  return "system";
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [theme, setCurrentTheme] = useState(storedTheme);
  useLayoutEffect(() => {
    if (theme === "system") delete document.documentElement.dataset.theme;
    else document.documentElement.dataset.theme = theme;
  }, [theme]);

  function setTheme(next: Theme) {
    setCurrentTheme(next);
    try {
      if (next === "system") window.localStorage.removeItem(key);
      else window.localStorage.setItem(key, next);
    } catch { /* 使用当前页面的主题偏好。 */ }
  }

  function toggle() {
    const current = theme === "system"
      ? (window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light")
      : theme;
    setTheme(current === "dark" ? "light" : "dark");
  }

  return <ThemeContext.Provider value={{ theme, setTheme, toggle }}>{children}</ThemeContext.Provider>;
}

export function ThemeButton({ className }: { className?: string } = {}) {
  const { toggle } = useTheme();
  return <Button variant="ghost" size="icon" onClick={toggle} className={className} aria-label="切换主题" title="切换主题">
    <Moon size={17} className="[display:var(--hp-theme-moon)]" aria-hidden="true" />
    <Sun size={17} className="[display:var(--hp-theme-sun)]" aria-hidden="true" />
  </Button>;
}
