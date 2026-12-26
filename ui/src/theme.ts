import { useSyncExternalStore } from "react";

export type ThemeChoice = "light" | "dark" | "system";
export const THEME_STORAGE_KEY = "entitybase-theme";
const listeners = new Set<() => void>();
let currentChoice: ThemeChoice = "system";
let media: MediaQueryList | null = null;

function readStoredChoice(): ThemeChoice {
  try {
    const value = window.localStorage.getItem(THEME_STORAGE_KEY);
    return value === "light" || value === "dark" || value === "system"
      ? value
      : "system";
  } catch {
    return "system";
  }
}

function systemIsDark(): boolean {
  try {
    return window.matchMedia("(prefers-color-scheme: dark)").matches;
  } catch {
    return false;
  }
}

function apply(choice: ThemeChoice): void {
  const root = document.documentElement;
  // Switch at once: color transitions would leave text unreadable midway.
  root.classList.add("theme-switching");
  root.classList.toggle(
    "dark",
    choice === "dark" || (choice === "system" && systemIsDark()),
  );
  // Reading a color applies the new theme before transitions come back.
  void getComputedStyle(root).color;
  root.classList.remove("theme-switching");
}

function notify(): void {
  for (const listener of listeners) listener();
}

function updateMediaSubscription(): void {
  if (media) media.removeEventListener("change", handleSystemChange);
  media = null;
  if (currentChoice !== "system") return;
  try {
    media = window.matchMedia("(prefers-color-scheme: dark)");
    media.addEventListener("change", handleSystemChange);
  } catch {
    media = null;
  }
}

function handleSystemChange(): void {
  if (currentChoice === "system") {
    apply(currentChoice);
    notify();
  }
}

export function initializeTheme(): ThemeChoice {
  currentChoice = readStoredChoice();
  apply(currentChoice);
  updateMediaSubscription();
  return currentChoice;
}

export function getThemeChoice(): ThemeChoice {
  return currentChoice;
}

export function isDarkTheme(): boolean {
  return document.documentElement.classList.contains("dark");
}

function getSnapshot(): string {
  return `${currentChoice}:${isDarkTheme() ? "dark" : "light"}`;
}

/** Shows the other theme, following the system again when both agree. */
export function toggleTheme(): void {
  const nextIsDark = !isDarkTheme();
  if (nextIsDark === systemIsDark()) setThemeChoice("system");
  else setThemeChoice(nextIsDark ? "dark" : "light");
}

export function setThemeChoice(choice: ThemeChoice): void {
  currentChoice = choice;
  try {
    window.localStorage.setItem(THEME_STORAGE_KEY, choice);
  } catch {
    // Theme selection still works for the current page if storage is blocked.
  }
  apply(choice);
  updateMediaSubscription();
  notify();
}

export function useTheme() {
  const snapshot = useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getSnapshot,
    () => "system:light",
  );
  const [choice, visible] = snapshot.split(":");
  return { choice: choice as ThemeChoice, isDark: visible === "dark" };
}

export function resetThemeForTests(): void {
  if (media) media.removeEventListener("change", handleSystemChange);
  media = null;
  currentChoice = "system";
  document.documentElement.classList.remove("dark");
  listeners.clear();
}
