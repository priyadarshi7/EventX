/** The wordmark: the headline face, heavy, with the X in the accent. That is the whole logo. */
export function Logo({ className = "" }: { className?: string }) {
  return (
    <span className={`font-display font-bold ${className}`}>
      event<span className="text-brand">X</span>
    </span>
  );
}
