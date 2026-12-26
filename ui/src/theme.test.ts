import { afterEach, describe, expect, it, vi } from "vitest";
import {
  getThemeChoice,
  initializeTheme,
  resetThemeForTests,
  setThemeChoice,
  THEME_STORAGE_KEY,
  toggleTheme,
} from "./theme";

const listeners = new Set<(event: MediaQueryListEvent) => void>();
let systemDark = false;

function stubMatchMedia() {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: systemDark,
    media: query,
    addEventListener: (
      _: string,
      callback: (event: MediaQueryListEvent) => void,
    ) => listeners.add(callback),
    removeEventListener: (
      _: string,
      callback: (event: MediaQueryListEvent) => void,
    ) => listeners.delete(callback),
    addListener: () => undefined,
    removeListener: () => undefined,
    onchange: null,
    dispatchEvent: () => true,
  }));
}

afterEach(() => {
  resetThemeForTests();
  localStorage.clear();
  listeners.clear();
  systemDark = false;
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("theme preference", () => {
  it("loads and saves a stored light or dark choice", () => {
    stubMatchMedia();
    localStorage.setItem(THEME_STORAGE_KEY, "dark");
    expect(initializeTheme()).toBe("dark");
    expect(document.documentElement.classList.contains("dark")).toBe(true);
    setThemeChoice("light");
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe("light");
    expect(document.documentElement.classList.contains("dark")).toBe(false);
  });

  it("follows system color changes while system is selected", () => {
    stubMatchMedia();
    expect(initializeTheme()).toBe("system");
    expect(document.documentElement.classList.contains("dark")).toBe(false);
    systemDark = true;
    for (const listener of listeners)
      listener({ matches: true } as MediaQueryListEvent);
    expect(document.documentElement.classList.contains("dark")).toBe(true);
    setThemeChoice("light");
    systemDark = false;
    for (const listener of listeners)
      listener({ matches: false } as MediaQueryListEvent);
    expect(document.documentElement.classList.contains("dark")).toBe(false);
    expect(getThemeChoice()).toBe("light");
  });

  it("toggles the visible theme and returns to the system choice", () => {
    stubMatchMedia();
    systemDark = true;
    initializeTheme();
    toggleTheme();
    expect(getThemeChoice()).toBe("light");
    expect(document.documentElement.classList.contains("dark")).toBe(false);
    toggleTheme();
    expect(getThemeChoice()).toBe("system");
    expect(document.documentElement.classList.contains("dark")).toBe(true);
  });

  it("uses the system default and stays usable when storage is unavailable", () => {
    stubMatchMedia();
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    expect(initializeTheme()).toBe("system");
    expect(() => setThemeChoice("dark")).not.toThrow();
    expect(document.documentElement.classList.contains("dark")).toBe(true);
  });
});
