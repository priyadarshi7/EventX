"use client";

// Adapted from Aceternity UI "Apple Cards Carousel" (free component,
// https://ui.aceternity.com/components/apple-cards-carousel).
// Changes: each card is a link to a page instead of opening a modal, framer-motion import,
// plain <img>, and labelled scroll buttons.
import { IconArrowNarrowLeft, IconArrowNarrowRight } from "@tabler/icons-react";
import { motion } from "framer-motion";
import Link from "next/link";
import { useCallback, useEffect, useRef, useState } from "react";

export interface CarouselCard {
  href: string;
  image: string;
  category: string;
  title: string;
}

export function CardCarousel({ cards }: { cards: readonly CarouselCard[] }) {
  const track = useRef<HTMLUListElement>(null);
  const [edges, setEdges] = useState({ left: false, right: true });

  const measure = useCallback(() => {
    const el = track.current;
    if (el) setEdges({ left: el.scrollLeft > 4, right: el.scrollLeft < el.scrollWidth - el.clientWidth - 4 });
  }, []);

  useEffect(() => {
    // Measured on the next frame, after layout, and again whenever the window changes.
    const frame = requestAnimationFrame(measure);
    window.addEventListener("resize", measure);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", measure);
    };
  }, [measure]);

  const scroll = (direction: 1 | -1) => track.current?.scrollBy({ left: direction * 420, behavior: "smooth" });

  return (
    <div className="relative">
      <ul
        ref={track}
        onScroll={measure}
        // The padding lines the first card up with the page while the row bleeds to both edges.
        className="flex snap-x snap-mandatory scroll-px-5 gap-5 overflow-x-auto px-[max(1.25rem,calc((100vw-72rem)/2+1.25rem))] py-3 [scrollbar-width:none]"
      >
        {cards.map((card, i) => (
          <motion.li
            key={card.href}
            initial={{ opacity: 0, y: 28 }}
            whileInView={{ opacity: 1, y: 0 }}
            viewport={{ once: true }}
            transition={{ duration: 0.5, delay: Math.min(i, 5) * 0.09, ease: "easeOut" }}
            className="shrink-0 snap-start"
          >
            <Link href={card.href} className="group relative flex h-[25rem] w-64 flex-col overflow-hidden rounded-[2rem] bg-zinc-900 md:h-[34rem] md:w-[22rem]">
              {/* eslint-disable-next-line @next/next/no-img-element */}
              <img src={card.image} alt="" loading="lazy" decoding="async" className="absolute inset-0 size-full object-cover transition-transform duration-700 ease-out group-hover:scale-110" />
              <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-b from-black/70 via-black/10 to-black/20" />
              <span className="relative z-10 p-7 md:p-8">
                <span className="block text-sm font-medium text-white/85 md:text-base">{card.category}</span>
                <span className="font-display mt-2 block max-w-[12ch] text-3xl font-semibold leading-[1.05] text-white md:text-[2.6rem]">{card.title}</span>
              </span>
            </Link>
          </motion.li>
        ))}
      </ul>
      <div className="mx-auto mt-3 flex max-w-6xl justify-end gap-2 px-5">
        <ArrowButton label="Scroll back" disabled={!edges.left} onClick={() => scroll(-1)}>
          <IconArrowNarrowLeft className="size-6" />
        </ArrowButton>
        <ArrowButton label="Scroll forward" disabled={!edges.right} onClick={() => scroll(1)}>
          <IconArrowNarrowRight className="size-6" />
        </ArrowButton>
      </div>
    </div>
  );
}

function ArrowButton({ label, children, ...props }: { label: string } & React.ComponentPropsWithoutRef<"button">) {
  return (
    <button type="button" aria-label={label} {...props} className="flex size-11 items-center justify-center rounded-full bg-muted text-foreground transition-colors hover:bg-border disabled:opacity-40">
      {children}
    </button>
  );
}
