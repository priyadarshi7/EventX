/** The large heading that opens a section. */
export function SectionTitle({ id, children }: { id: string; children: React.ReactNode }) {
  return (
    <h2 id={id} className="max-w-3xl text-[clamp(2.25rem,5vw,4rem)] font-semibold leading-[1.02]">
      {children}
    </h2>
  );
}
