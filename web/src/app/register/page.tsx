"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";

import { useAuth } from "@/components/auth-provider";
import { AuthShell } from "@/components/auth-shell";
import { Field, FormError, SubmitButton } from "@/components/form";
import { GoogleButton } from "@/components/google-button";
import { friendlyError } from "@/lib/messages";
import { safeNext } from "@/lib/nav";

// useSearchParams reads the URL at request time, so the form sits inside Suspense
// and the rest of the page stays part of the static shell.
export default function RegisterPage() {
  return (
    <AuthShell headline="Get in on the night." title="Join eventX." intro="One account for every movie, gig and match.">
      <Suspense fallback={null}>
        <Form />
      </Suspense>
    </AuthShell>
  );
}

function Form() {
  const { register } = useAuth();
  const router = useRouter();
  const next = safeNext(useSearchParams().get("next")); // attacker-controlled: only in-site paths pass
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setPending(true);
    setError(null);
    try {
      await register(String(form.get("email")), String(form.get("name")), String(form.get("password")));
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
        <FormError message={error} />
        <Field label="Name" id="name" autoComplete="name" required maxLength={100} />
        <Field label="Email" id="email" type="email" autoComplete="email" required />
        <Field label="Password" id="password" type="password" autoComplete="new-password" required minLength={8} maxLength={128} />
        <p className="!mt-2 text-sm text-muted-foreground">At least 8 characters.</p>
        <SubmitButton pending={pending}>Create account</SubmitButton>
      </form>
      <p className="text-center text-muted-foreground">
        Already registered?{" "}
        <Link href={`/login?next=${encodeURIComponent(next)}`} className="font-bold text-foreground underline underline-offset-4 transition-colors hover:text-rose-600">
          Sign in
        </Link>
      </p>
    </div>
  );
}
