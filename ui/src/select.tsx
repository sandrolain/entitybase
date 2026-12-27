import { ChevronDown } from "lucide-react";
import type { ComponentProps } from "react";

/** A native select with our own arrow: browsers place theirs differently. */
export function Select({
  className = "",
  wrapperClassName = "",
  ...props
}: ComponentProps<"select"> & { wrapperClassName?: string }) {
  return (
    <span className={`relative block min-w-0 ${wrapperClassName}`}>
      <select {...props} className={`${className} appearance-none pr-9`} />
      <ChevronDown
        aria-hidden="true"
        className="pointer-events-none absolute top-1/2 right-3 size-4 -translate-y-1/2 text-muted-foreground"
      />
    </span>
  );
}
