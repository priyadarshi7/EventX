"use client";

// Adapted from Aceternity UI "Flip Words" (free component, https://ui.aceternity.com/components/flip-words).
// Changes: framer-motion import, the timer is cleared on unmount, and one still word for reduced motion.
import { AnimatePresence, motion, useReducedMotion } from "framer-motion";
import { useEffect, useState } from "react";

import { cn } from "@/lib/utils";

export function FlipWords({ words, duration = 2600, className }: { words: readonly string[]; duration?: number; className?: string }) {
  const [index, setIndex] = useState(0);
  const still = useReducedMotion();

  useEffect(() => {
    if (still) return;
    const timer = setTimeout(() => setIndex((i) => (i + 1) % words.length), duration);
    return () => clearTimeout(timer);
  }, [index, duration, words.length, still]);

  const word = words[index];
  return (
    <AnimatePresence mode="popLayout" initial={false}>
      <motion.span
        key={word}
        initial={{ opacity: 0, y: 16 }}
        animate={{ opacity: 1, y: 0 }}
        exit={{ opacity: 0, y: -40, x: 40, filter: "blur(8px)", scale: 1.6 }}
        transition={{ type: "spring", stiffness: 110, damping: 12 }}
        className={cn("inline-block whitespace-nowrap", className)}
      >
        {word.split("").map((letter, i) => (
          <motion.span
            key={`${word}-${i}`}
            initial={{ opacity: 0, y: 14, filter: "blur(10px)" }}
            animate={{ opacity: 1, y: 0, filter: "blur(0px)" }}
            transition={{ delay: i * 0.045, duration: 0.25 }}
            className="inline-block"
          >
            {letter}
          </motion.span>
        ))}
      </motion.span>
    </AnimatePresence>
  );
}
