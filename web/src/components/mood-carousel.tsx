import { CardCarousel } from "@/components/aceternity/card-carousel";
import { MOODS } from "@/lib/imagery";
import { categoryLabel } from "@/lib/slug";

/** The tall category cards of one city, edge to edge. `skip` leaves out the one being looked at. */
export function MoodCarousel({ citySlug, skip }: { citySlug: string; skip?: string }) {
  return (
    <div className="relative left-1/2 w-screen -translate-x-1/2">
      <CardCarousel
        cards={MOODS.filter((m) => m.category !== skip).map((m) => ({
          href: `/${citySlug}/${m.category}`,
          image: m.image,
          category: categoryLabel(m.category) ?? m.category,
          title: m.title,
        }))}
      />
    </div>
  );
}
