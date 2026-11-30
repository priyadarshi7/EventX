import type { NextConfig } from "next";

// The browser talks only to this app; this app forwards /api/* to the API gateway, the one
// door in front of auth, catalog, booking and payment. The gateway owns routing, rate
// limits and which paths are public at all, so adding or hiding a route never touches the
// web app. SERVER-side address: the browser never sees it.
const GATEWAY_URL = process.env.GATEWAY_URL ?? "http://localhost:8000";

const nextConfig: NextConfig = {
  cacheComponents: true,
  partialPrefetching: true,
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },

  // One origin for the browser. No CORS to configure, and the HttpOnly,
  // SameSite=Strict refresh cookie works because every request is same-site.
  // /api/auth/x -> gateway /auth/x, /api/catalog/x -> /catalog/x, /api/booking/x -> /booking/x,
  // /api/payment/payments... -> /payment/payments... (the gateway decides what exists).
  async rewrites() {
    return [{ source: "/api/:path*", destination: `${GATEWAY_URL}/:path*` }];
  },
};

export default nextConfig;
