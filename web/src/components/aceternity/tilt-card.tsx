"use client";

// Adapted from Aceternity UI "3D Card Effect" (free component, https://ui.aceternity.com/components/3d-card-effect).
// Changes: the lifted layers are driven by CSS (a --z variable on hover) instead of per-item effects,
// and the tilt stays off for touch and reduced motion.
import { useRef } from "react";

import { cn } from "@/lib/utils";

/** Tilts toward the pointer. Children marked with <Lift> rise off the card while it is hovered. */
export function TiltCard({ children, className }: { children: React.ReactNode; className?: string }) {
  const ref = useRef<HTMLDivElement>(null);

  function tilt(e: React.PointerEvent) {
    const el = ref.current;
    if (!el || e.pointerType !== "mouse" || window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    const box = el.getBoundingClientRect();
    const x = (e.clientX - box.left - box.width / 2) / (box.width / 14);
    const y = (e.clientY - box.top - box.height / 2) / (box.height / 12);
    el.style.transform = `rotateY(${x}deg) rotateX(${-y}deg)`;
  }

  return (
    <div className="h-full [perspective:1000px]">
      <div
        ref={ref}
        onPointerMove={tilt}
        onPointerLeave={() => ref.current && (ref.current.style.transform = "")}
        className={cn("group/tilt relative h-full transition-transform duration-200 ease-out [transform-style:preserve-3d]", className)}
      >
        {children}
      </div>
    </div>
  );
}

/** A layer that floats `z` pixels above its card on hover. */
export function Lift({ children, z, className }: { children: React.ReactNode; z: number; className?: string }) {
  return (
    <div
      style={{ "--z": `${z}px` } as React.CSSProperties}
      className={cn("transition-transform duration-300 ease-out [transform-style:preserve-3d] group-hover/tilt:[transform:translateZ(var(--z))]", className)}
    >
      {children}
    </div>
  );
}
