/** 150 -> "2h 30m", 45 -> "45m", 120 -> "2h". */
export function formatDuration(minutes: number): string {
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  if (h === 0) return `${m}m`;
  return m === 0 ? `${h}h` : `${h}h ${m}m`;
}

/**
 * Money arrives as integer paise and is formatted only for display:
 * 45000 -> "₹450", 45050 -> "₹450.50". Never do arithmetic on the string.
 */
export function formatPrice(paise: number): string {
  const rupees = paise / 100;
  return new Intl.NumberFormat("en-IN", {
    style: "currency",
    currency: "INR",
    minimumFractionDigits: paise % 100 === 0 ? 0 : 2,
    maximumFractionDigits: 2,
  }).format(rupees);
}

const IST = "Asia/Kolkata";

/** Showtimes are shown in India time whatever the viewer's device says. */
export function formatShowTime(iso: string): string {
  return new Intl.DateTimeFormat("en-IN", { timeZone: IST, hour: "numeric", minute: "2-digit", hour12: true })
    .format(new Date(iso))
    .toUpperCase();
}

export function formatShowDate(iso: string): string {
  return new Intl.DateTimeFormat("en-IN", { timeZone: IST, weekday: "short", day: "numeric", month: "short" }).format(
    new Date(iso),
  );
}

/** The date as a calendar tile shows it: "29" and "NOV". */
export function showDay(iso: string): { day: string; month: string } {
  const part = (options: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat("en-IN", { timeZone: IST, ...options }).format(new Date(iso));
  return { day: part({ day: "numeric" }), month: part({ month: "short" }).toUpperCase() };
}
