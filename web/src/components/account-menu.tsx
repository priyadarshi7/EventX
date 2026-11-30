"use client";

import { Dialog } from "@base-ui/react/dialog";
import Link from "next/link";
import { useState } from "react";

import { Logo } from "@/components/logo";

export interface MenuLink {
  href: string;
  label: string;
}

const round = "flex size-10 items-center justify-center rounded-full bg-muted";

/** Phones and tablets: every account destination in one full-screen menu. */
export function AccountMenu({ name, links, onSignOut }: { name: string; links: MenuLink[]; onSignOut: () => void }) {
  const [open, setOpen] = useState(false);
  const close = () => setOpen(false);

  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger aria-label="Open menu" className={`${round} lg:hidden`}>
        <Icon d="M4 8h16M4 16h16" />
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Popup className="fixed inset-0 z-50 flex flex-col overflow-y-auto bg-background px-5 pb-8 transition-opacity duration-200 data-[ending-style]:opacity-0 data-[starting-style]:opacity-0 lg:hidden">
          <div className="flex h-[4.5rem] shrink-0 items-center justify-between">
            <Link href="/" aria-label="eventX" onClick={close} className="text-[26px] leading-none">
              <Logo />
            </Link>
            <Dialog.Close aria-label="Close menu" className={round}>
              <Icon d="M6 6l12 12M18 6L6 18" />
            </Dialog.Close>
          </div>

          <Dialog.Title className="mt-8 text-lg font-semibold text-muted-foreground">{name}</Dialog.Title>
          <nav aria-label="Menu" className="mt-4">
            <ul>
              {links.map((l, i) => (
                <li key={l.href} className="animate-blur-in border-b border-border" style={{ animationDelay: `${i * 60}ms` }}>
                  <Link href={l.href} onClick={close} className="font-display block py-5 text-3xl font-bold leading-tight">
                    {l.label}
                  </Link>
                </li>
              ))}
            </ul>
          </nav>

          <button
            type="button"
            onClick={() => {
              close();
              onSignOut();
            }}
            className="mt-auto w-full shrink-0 rounded-full border border-border-strong px-8 py-4 font-bold"
          >
            Sign out
          </button>
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

function Icon({ d }: { d: string }) {
  return (
    <svg aria-hidden="true" viewBox="0 0 24 24" className="size-5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round">
      <path d={d} />
    </svg>
  );
}
