import { Marquee } from "@/components/magic/marquee";
import { HERO_WALL } from "@/lib/imagery";

const COLUMNS = [0, 1, 2].map((c) => HERO_WALL.filter((_, i) => i % 3 === c).slice(0, 6));

/**
 * Sign-in and registration: moving columns of photographs on one side, the form on the other.
 * On a phone the photographs become one short strip above the form.
 */
export function AuthShell({ headline, title, intro, children }: { headline: string; title: string; intro: string; children: React.ReactNode }) {
  return (
    <div className="relative left-1/2 -my-8 grid w-screen -translate-x-1/2 lg:min-h-[calc(100svh-4.5rem)] lg:grid-cols-2">
      {/* Stays one screen tall, so the headline is in view even when the form is taller. */}
      <div className="sticky top-[4.5rem] hidden h-[calc(100svh-4.5rem)] self-start overflow-hidden bg-zinc-950 lg:block">
        {/* Taken out of the flow, so the form decides the height and the photographs fill it. */}
        <div aria-hidden="true" className="absolute inset-0 grid grid-cols-3 gap-4 px-4">
          {COLUMNS.map((images, c) => (
            <Marquee key={c} vertical reverse={c === 1} repeat={2} className="h-full py-0 [--gap:1rem] [--duration:50s]">
              {() =>
                images.map((src) => (
                  // eslint-disable-next-line @next/next/no-img-element
                  <img key={src} src={src} alt="" decoding="async" className="aspect-[3/4] w-full rounded-2xl object-cover" />
                ))
              }
            </Marquee>
          ))}
        </div>
        <span aria-hidden="true" className="absolute inset-0 bg-gradient-to-t from-black via-black/45 to-transparent" />
        <p className="font-display absolute inset-x-0 bottom-0 p-12 text-[clamp(3rem,5vw,5rem)] font-bold leading-[0.95] text-white">{headline}</p>
      </div>

      <div className="flex min-w-0 flex-col">
        <div aria-hidden="true" className="lg:hidden">
          <Marquee repeat={2} className="py-0 [--gap:0.75rem]">
            {() =>
              COLUMNS[0].map((src) => (
                // eslint-disable-next-line @next/next/no-img-element
                <img key={src} src={src} alt="" decoding="async" className="h-32 w-44 shrink-0 object-cover" />
              ))
            }
          </Marquee>
        </div>

        <div className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center gap-8 px-5 py-12">
          <header className="space-y-3">
            <h1 className="animate-blur-in text-[clamp(2.75rem,6vw,4.25rem)] font-bold leading-[0.95]">{title}</h1>
            <p className="text-lg text-muted-foreground">{intro}</p>
          </header>
          {children}
        </div>
      </div>
    </div>
  );
}
