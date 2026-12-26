import { useEffect, useState } from "react";

export function CopyButton({
  value,
  label = "Copy",
}: {
  value: string;
  label?: string;
}) {
  const [message, setMessage] = useState("");
  useEffect(() => {
    if (!message) return;
    const timer = setTimeout(() => setMessage(""), 2000);
    return () => clearTimeout(timer);
  }, [message]);
  async function copy() {
    try {
      if (!navigator.clipboard?.writeText)
        throw new Error("Clipboard unavailable");
      await navigator.clipboard.writeText(value);
      setMessage("Copied");
    } catch {
      setMessage("Copy failed");
    }
  }
  return (
    <span className="inline-flex items-center gap-2">
      <span
        className="whitespace-nowrap text-xs text-muted-foreground"
        role="status"
      >
        {message}
      </span>
      <button
        type="button"
        className="shrink-0 whitespace-nowrap rounded-md border bg-card px-3 py-1.5 text-sm font-medium hover:bg-muted"
        onClick={() => void copy()}
      >
        {label}
      </button>
    </span>
  );
}
