// Adds DOM matchers (toBeInTheDocument, toHaveAttribute, ...) to expect().
import "@testing-library/jest-dom/vitest";

// jsdom has no layout, so it lacks the two observers the animated components use. Every browser
// has them; these stand-ins observe nothing, which is the truth in a page with no layout.
class NoopObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
  takeRecords() {
    return [];
  }
}
globalThis.ResizeObserver ??= NoopObserver as unknown as typeof ResizeObserver;
globalThis.IntersectionObserver ??= NoopObserver as unknown as typeof IntersectionObserver;
