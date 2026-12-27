/** The brand mark: three records, shaped as an E, inside a JSON object. */
export function Logo({ className }: { className?: string }) {
  // The same drawing is in assets/logo-light.svg and assets/logo-dark.svg.
  return (
    <svg viewBox="0 0 32 32" aria-hidden="true" className={className}>
      <g
        className="stroke-logo-brace"
        fill="none"
        strokeWidth="3.6"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path d="M8 4C4.8 4 4.8 6.5 4.8 10C4.8 14 4 16 2 16C4 16 4.8 18 4.8 22C4.8 25.5 4.8 28 8 28" />
        <path d="M24 4C27.2 4 27.2 6.5 27.2 10C27.2 14 28 16 30 16C28 16 27.2 18 27.2 22C27.2 25.5 27.2 28 24 28" />
      </g>
      <g className="fill-logo-record">
        <rect x="10" y="8" width="12" height="4" rx="0.8" />
        <rect x="10" y="14" width="8" height="4" rx="0.8" />
        <rect x="10" y="20" width="12" height="4" rx="0.8" />
      </g>
    </svg>
  );
}
