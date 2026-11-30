import type { Metadata } from "next";
import localFont from "next/font/local";
import { Suspense } from "react";

import { AuthProvider } from "@/components/auth-provider";
import { Footer } from "@/components/footer";
import { Header } from "@/components/header";
import { SearchMenu } from "@/components/search-menu";

import "./globals.css";

// One family for the whole brand, self-hosted: General Sans (Fontshare, Indian Type Foundry).
const brand = localFont({
  variable: "--font-brand",
  src: [
    { path: "../fonts/general-sans-400.woff2", weight: "400" },
    { path: "../fonts/general-sans-500.woff2", weight: "500" },
    { path: "../fonts/general-sans-600.woff2", weight: "600" },
    { path: "../fonts/general-sans-700.woff2", weight: "700 900" },
  ],
});

export const metadata: Metadata = {
  title: { default: "eventX: find your seat", template: "%s | eventX" },
  description: "Book tickets for movies, concerts, comedy and sports.",
};

export default function RootLayout({ children }: LayoutProps<"/">) {
  return (
    <html lang="en" className={`${brand.variable} h-full antialiased`}>
      <body className="flex min-h-full flex-col">
        <AuthProvider>
          <Header
            search={
              <Suspense fallback={<span className="h-10 w-10 rounded-full bg-muted md:w-64" />}>
                <SearchMenu />
              </Suspense>
            }
          />
          <main className="mx-auto w-full max-w-6xl flex-1 px-5 py-8">{children}</main>
          <Footer />
        </AuthProvider>
      </body>
    </html>
  );
}
