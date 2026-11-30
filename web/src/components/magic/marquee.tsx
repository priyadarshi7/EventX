// Adapted from Magic UI "Marquee" (MIT, https://magicui.design/docs/components/marquee).
// Changes: children is a function of "is this a repeat?", so repeated copies can be hidden from
// screen readers and the keyboard, and it stands still for reduced motion. It can run vertically.
import { cn } from "@/lib/utils";

export function Marquee({
  children,
  className,
  reverse = false,
  repeat = 3,
  vertical = false,
}: {
  children: (isCopy: boolean) => React.ReactNode;
  className?: string;
  reverse?: boolean;
  repeat?: number;
  vertical?: boolean;
}) {
  return (
    <div className={cn("group flex gap-(--gap) overflow-hidden py-2 [--duration:40s] [--gap:1.25rem]", vertical && "flex-col", className)}>
      {Array.from({ length: repeat }, (_, i) => (
        <div
          key={i}
          aria-hidden={i > 0 || undefined}
          className={cn(
            "flex shrink-0 justify-around gap-(--gap) group-focus-within:[animation-play-state:paused] group-hover:[animation-play-state:paused] motion-reduce:animate-none",
              vertical ? "animate-marquee-vertical flex-col" : "animate-marquee",
            reverse && "[animation-direction:reverse]",
          )}
        >
          {children(i > 0)}
        </div>
      ))}
    </div>
  );
}
