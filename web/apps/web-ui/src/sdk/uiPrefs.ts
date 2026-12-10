import { createContext, createElement, useContext, useRef, useState, type ReactNode } from "react";

export type BusySendBehavior = "steer" | "followup" | "interrupt" | "block";

export interface UIPrefs {
  toolDisplay: "collapsed" | "expand_active" | "compact";
  thinkingDisplay: "auto_collapse" | "always_collapsed" | "always_expanded" | "hidden";
  busySendBehavior: BusySendBehavior;
  hiddenDefaultWorkspaces: readonly string[];
}

const storageKey = "half-pi.ui.prefs.v1";

export const defaultUIPrefs: Readonly<UIPrefs> = {
  toolDisplay: "collapsed",
  thinkingDisplay: "auto_collapse",
  busySendBehavior: "steer",
  hiddenDefaultWorkspaces: [],
};

type ChoiceKey = "toolDisplay" | "thinkingDisplay" | "busySendBehavior";

const choices: { [Key in ChoiceKey]: readonly UIPrefs[Key][] } = {
  toolDisplay: ["collapsed", "expand_active", "compact"],
  thinkingDisplay: ["auto_collapse", "always_collapsed", "always_expanded", "hidden"],
  busySendBehavior: ["steer", "followup", "interrupt", "block"],
};

function normalizeHiddenList(input: unknown, fallback: readonly string[]): readonly string[] {
  if (!Array.isArray(input)) return fallback;
  const seen = new Set<string>();
  const result: string[] = [];
  for (const item of input) {
    if (typeof item !== "string") continue;
    const trimmed = item.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    result.push(trimmed);
    if (result.length >= 128) break;
  }
  return result;
}

function sameStringList(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((value, index) => value === b[index]);
}

function normalizePrefs(input: unknown, fallback = defaultUIPrefs): UIPrefs {
  const values = input && typeof input === "object" ? input as Partial<UIPrefs> : {};
  function choice<Key extends ChoiceKey>(key: Key): UIPrefs[Key] {
    const allowed: readonly UIPrefs[Key][] = choices[key];
    const value = values[key];
    return value !== undefined && allowed.includes(value) ? value : fallback[key];
  }
  return {
    toolDisplay: choice("toolDisplay"),
    thinkingDisplay: choice("thinkingDisplay"),
    busySendBehavior: choice("busySendBehavior"),
    hiddenDefaultWorkspaces: values.hiddenDefaultWorkspaces !== undefined
      ? normalizeHiddenList(values.hiddenDefaultWorkspaces, fallback.hiddenDefaultWorkspaces)
      : fallback.hiddenDefaultWorkspaces,
  };
}

function readPrefs(): UIPrefs {
  try {
    return normalizePrefs(JSON.parse(window.localStorage.getItem(storageKey) ?? "null"));
  } catch {
    return { ...defaultUIPrefs };
  }
}

const UIPrefsContext = createContext({
  prefs: defaultUIPrefs,
  updatePrefs: (_patch: Partial<UIPrefs>) => {},
});

export function UIPrefsProvider({ children }: { children: ReactNode }) {
  const [prefs, setPrefs] = useState(readPrefs);
  const current = useRef(prefs);

  function updatePrefs(patch: Partial<UIPrefs>) {
    const previous = current.current;
    const next = normalizePrefs(patch, previous);
    if (next.toolDisplay === previous.toolDisplay && next.thinkingDisplay === previous.thinkingDisplay &&
      next.busySendBehavior === previous.busySendBehavior &&
      sameStringList(next.hiddenDefaultWorkspaces, previous.hiddenDefaultWorkspaces)) return;
    current.current = next;
    setPrefs(next);
    const { hiddenDefaultWorkspaces, ...rest } = next;
    const stored = hiddenDefaultWorkspaces.length > 0 ? next : rest;
    try { window.localStorage.setItem(storageKey, JSON.stringify(stored)); } catch { /* 保留本页偏好。 */ }
  }

  return createElement(UIPrefsContext.Provider, { value: { prefs, updatePrefs } }, children);
}

export function useUIPrefs() {
  return useContext(UIPrefsContext);
}
