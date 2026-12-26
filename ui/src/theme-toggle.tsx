import { Moon, Sun } from "lucide-react";
import { toggleTheme, useTheme } from "./theme";

export function ThemeToggle() {
  const { isDark } = useTheme();
  const label = `Switch to ${isDark ? "light" : "dark"} theme`;
  const Icon = isDark ? Sun : Moon;
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={toggleTheme}
      className="inline-flex size-10 shrink-0 items-center justify-center rounded-md border bg-card text-card-foreground transition-colors hover:bg-muted"
    >
      <Icon aria-hidden="true" className="size-4" />
    </button>
  );
}
