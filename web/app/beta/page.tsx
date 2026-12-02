import type { Metadata } from "next";
import { headers } from "next/headers";
import { getTranslations } from "next-intl/server";
import { redirect } from "next/navigation";
import { BetaSurface } from "@/components/beta/beta-surface";
import { fetchSessionStatus } from "@/lib/api-client";
import { betaInviteEmail, isBetaEnabled } from "@/lib/beta/config";

/**
 * Closed-beta surface (BRAWUKA-970, spec 0001 §Closed beta).
 *
 * The proxy rewrites every refused page request here, so this route is the one
 * place an uninvited visitor can see. It is also reachable directly:
 *
 * - admitted identity → `/`, nothing to do here;
 * - gate off → `/`, the beta page must never be a dead end;
 * - signed-in but refused → the refusal state (the gate's response already
 *   cleared the session cookies);
 * - anonymous → the invitation state.
 */
export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("beta");
  return {
    title: `${t("title")} · CafeMood`,
    robots: { index: false, follow: false },
  };
}

export default async function BetaPage({
  searchParams,
}: {
  searchParams?: Promise<Record<string, string | string[] | undefined>>;
}) {
  if (!isBetaEnabled()) redirect("/");

  const params = (await searchParams) ?? {};
  const requestHeaders = await headers();
  let deniedFromSession = false;

  if (requestHeaders.get("cookie")) {
    const res = await fetchSessionStatus({ requestHeaders }).catch(() => null);
    if (res?.ok && res.data?.user) {
      if (res.data.beta_allowed) redirect("/");
      deniedFromSession = true;
    }
  }

  return (
    <BetaSurface
      denied={deniedFromSession || params.denied === "1"}
      inviteEmail={betaInviteEmail()}
    />
  );
}
