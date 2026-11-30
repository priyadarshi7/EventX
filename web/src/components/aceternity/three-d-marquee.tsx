"use client";

// Adapted from Aceternity UI "3D Marquee" (free component, https://ui.aceternity.com/components/3d-marquee).
// Changes: framer-motion import, images are decorative, no per-image hover or dashed grid lines,
// stands still for reduced motion, and the box takes the size its parent gives it.
import { motion, useReducedMotion } from "framer-motion";

import { cn } from "@/lib/utils";

const COLUMNS = 4;

export function ThreeDMarquee({ images, className }: { images: string[]; className?: string }) {
  const still = useReducedMotion();
  const size = Math.ceil(images.length / COLUMNS);
  const columns = Array.from({ length: COLUMNS }, (_, c) => images.slice(c * size, (c + 1) * size));

  return (
    <div aria-hidden="true" className={cn("overflow-hidden", className)}>
      <div className="flex size-full items-center justify-center">
        <div className="size-[1720px] shrink-0 scale-50 sm:scale-75 lg:scale-100">
          {/* Offsets chosen so the tilted sheet covers the whole box, short on a phone and tall on a desktop. */}
          <div
            style={{ transform: "rotateX(55deg) rotateY(0deg) rotateZ(-45deg)" }}
            className="relative right-[30%] top-[700px] grid size-full origin-top-left grid-cols-4 gap-8 transform-3d lg:right-[20%] lg:top-[650px]"
          >
            {columns.map((column, c) => (
              <motion.div
                key={c}
                animate={still ? undefined : { y: c % 2 === 0 ? 140 : -140 }}
                transition={{ duration: c % 2 === 0 ? 14 : 19, repeat: Infinity, repeatType: "reverse", ease: "easeInOut" }}
                className="flex flex-col gap-8"
              >
                {column.map((src) => (
                  // eslint-disable-next-line @next/next/no-img-element
                  <img key={src} src={src} alt="" width={970} height={700} decoding="async" className="aspect-[970/700] w-full rounded-2xl object-cover shadow-xl shadow-black/15" />
                ))}
              </motion.div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}
