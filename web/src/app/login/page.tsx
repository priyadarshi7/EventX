"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { AuthShell } from "@/components/auth-shell";
import { Field, FormError, SubmitButton } from "@/components/form";
import { GoogleButton } from "@/components/google-button";
import { googleError } from "@/lib/google";
import { friendlyError } from "@/lib/messages";
import { safeNext } from "@/lib/nav";

// useSearchParams reads the URL at request time, so the form sits inside Suspense
// and the rest of the page stays part of the static shell.
export default function LoginPage() {
  return (
    <AuthShell headline="Your seat is waiting." title="Welcome back." intro="Sign in to book seats and find your tickets.">
      <Suspense fallback={null}>
        <Form />
      </Suspense>
    </AuthShell>
  );
}

function Form() {
  const { login } = useAuth();
  const router = useRouter();
  const params = useSearchParams();
  const next = safeNext(params.get("next")); // attacker-controlled: only in-site paths pass
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const fromGoogle = pending ? null : googleError(params.get("error")); // a Google sign-in that came back failed

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setPending(true);
    setError(null);
    try {
      await login(String(form.get("email")), String(form.get("password")));
      router.push(next);
    } catch (err) {
      setError(friendlyError(err));
      setPending(false);
    }
  }

  return (
    <div className="space-y-8">
      <GoogleButton next={next} />
      <form onSubmit={onSubmit} className="space-y-5">
        <FormError message={error ?? fromGoogle} />
        <Field label="Email" id="email" type="email" autoComplete="email" required />
        <Field label="Password" id="password" type="password" autoComplete="current-password" required />
        <SubmitButton pending={pending}>Sign in</SubmitButton>
      </form>
      <p className="text-center text-muted-foreground">
        New here?{" "}
        <Link href={`/register?next=${encodeURIComponent(next)}`} className="font-bold text-foreground underline underline-offset-4 transition-colors hover:text-rose-600">
          Create an account
        </Link>
      </p>
    </div>
  );
}
