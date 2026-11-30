// @vitest-environment jsdom
import { render, waitFor } from "@testing-library/react";
import { StrictMode } from "react";
import { describe, expect, it } from "vitest";

import { NumberTicker } from "./wensity/count-up-animation";

/** The digits a sighted user sees, read from how far each digit strip has been rolled. */
function visibleDigits(container: HTMLElement): string {
  return [...container.querySelectorAll<HTMLElement>("[data-ticker-strip]")]
    .map((strip) => {
      const percent = /, (-?[\d.]+)%/.exec(strip.style.transform)?.[1] ?? "0";
      const turns = (-Number(percent) * 11) / 100; // the strip holds 11 glyphs
      return String(Math.round(turns) % 10);
    })
    .join("");
}

// React runs effects, cleans them up and runs them again in development (StrictMode), and Next
// does the same when it hides a page and shows it later. The paint loop has to survive that.
describe("NumberTicker, after its effects have been cleaned up and run again", () => {
  const ticker = (value: number) => (
    <StrictMode>
      <NumberTicker value={value} trigger="mount" duration={0.05} locales="en-IN" />
    </StrictMode>
  );

  it("rolls to the value it was mounted with", async () => {
    const { container } = render(ticker(3000));
    await waitFor(() => expect(visibleDigits(container)).toBe("3000"));
  });

  it("keeps following the value as it changes", async () => {
    const { container, rerender } = render(ticker(3000));
    await waitFor(() => expect(visibleDigits(container)).toBe("3000"));

    for (const next of [6000, 9000, 7000]) {
      rerender(ticker(next));
      await waitFor(() => expect(visibleDigits(container)).toBe(String(next)));
    }
  });
});
