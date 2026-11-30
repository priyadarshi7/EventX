import { Suspense } from "react";

import { FlipWords } from "@/components/aceternity/flip-words";
import { ThreeDMarquee } from "@/components/aceternity/three-d-marquee";
import { HomeShowcase } from "@/components/home-showcase";
import { HomeSkeleton } from "@/components/skeletons";
import { HERO_WALL } from "@/lib/imagery";

const FEELINGS = ["loud.", "funny.", "cinematic.", "electric."] as const;

export default function Home() {
  return (
    <div className="space-y-24 md:space-y-32">
      {/* Edge to edge, flush under the header. On a phone the wall sits above the words. */}
      <section className="relative left-1/2 -mt-8 w-screen -translate-x-1/2 overflow-hidden lg:h-[calc(100svh-4.5rem)] lg:max-h-[54rem] lg:min-h-[38rem]">
        <ThreeDMarquee images={HERO_WALL} className="h-80 sm:h-[26rem] lg:absolute lg:inset-y-0 lg:right-0 lg:h-full lg:w-[80%]" />
        {/* The wall dissolves into the page where the words are. */}
        <div aria-hidden="true" className="pointer-events-none absolute inset-0 hidden bg-gradient-to-r from-background from-32% via-background/90 via-49% to-transparent to-68% lg:block" />
        <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 top-48 h-32 bg-gradient-to-t from-background to-transparent sm:top-72 lg:hidden" />

        <div className="pointer-events-none relative z-10 mx-auto flex h-full max-w-6xl items-center px-5">
          <div className="pointer-events-auto space-y-8 pb-4">
            <h1 className="text-[clamp(3.25rem,7.6vw,7rem)] font-bold leading-[0.95]">
              {/* The changing word is for the eyes; a screen reader gets one whole sentence. */}
              <span className="sr-only">Make tonight unforgettable.</span>
              <span aria-hidden="true">
                Make
                <br />
                tonight
                <br />
                <FlipWords words={FEELINGS} className="text-brand" />
              </span>
            </h1>
            <p className="max-w-md text-lg leading-relaxed text-muted-foreground md:text-xl">
              Concerts, comedy, cinema and match days near you. Pick the exact seat and it is yours while you pay.
            </p>
            <div className="flex flex-wrap gap-3">
              <a href="#on-sale" className="rounded-full bg-rose-600 px-6 py-3.5 font-bold sm:px-8 sm:py-4 text-white shadow-lg shadow-rose-600/30 transition hover:-translate-y-0.5 hover:bg-rose-700">
                Find tickets
              </a>
              <a href="#cities" className="rounded-full border border-border-strong bg-background px-6 py-3.5 font-bold sm:px-8 sm:py-4 transition hover:-translate-y-0.5 hover:border-foreground">
                Choose your city
              </a>
            </div>
          </div>
        </div>
      </section>

      <Suspense fallback={<HomeSkeleton />}>
        <HomeShowcase />
      </Suspense>
    </div>
  );
}
