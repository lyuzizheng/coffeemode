"use client";

import { useState } from "react";
import { useTranslations } from "next-intl";
import { Button } from "@heroui/react";
import type { OAuthProvider } from "@/lib/auth/providers";

interface SignInButtonProps {
  provider: OAuthProvider;
  variant: "primary" | "outline";
  /** Disabled when auth cannot work (e.g. AUTH_SERVICE_URL not configured). */
  disabled?: boolean;
  /** Safe return path after OAuth callback (e.g. "/profile"). */
  next?: string;
}

/**
 * OAuth entry (BRAWUKA-1110). A native form POST to the same-origin
 * `/auth/sign-in` route — NOT a server action: the route returns the auth
 * service's redirect with its `Set-Cookie` headers, so the browser stores the
 * OAuth state cookie before it reaches Google. A server action's cookie copy
 * never made that trip. The POST also works without JavaScript; the pending
 * label is a progressive enhancement.
 */
export function SignInButton({ provider, variant, disabled, next }: SignInButtonProps) {
  const t = useTranslations("home");
  const [pending, setPending] = useState(false);

  const label = provider === "apple" ? t("continue_apple") : t("continue_google");

  return (
    <form
      action="/auth/sign-in"
      method="post"
      className="w-full"
      onSubmit={() => setPending(true)}
    >
      <input type="hidden" name="provider" value={provider} />
      {next ? <input type="hidden" name="next" value={next} /> : null}
      <Button
        type="submit"
        variant={variant}
        isDisabled={pending || disabled}
        className="w-full"
        aria-busy={pending}
      >
        {pending ? t("signing_in") : label}
      </Button>
    </form>
  );
}
