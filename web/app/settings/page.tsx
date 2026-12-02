import type { Metadata } from "next";
import { headers } from "next/headers";
import { getTranslations } from "next-intl/server";
import { fetchProfileAndStats } from "@/lib/api-client";
import { getCurrentUser } from "@/lib/auth/get-user";
import { profileFromUser } from "@/lib/auth/profiles";
import { SettingsView } from "@/components/settings/settings-view";

export const dynamic = "force-dynamic";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("settings");
  return {
    title: `${t("title")} · CafeMood`,
    robots: { index: false, follow: false },
  };
}

/** /settings (BRAWUKA-504): preferences + account + legal in one grouped
 * surface. Anonymous visitors keep Preferences + Legal; the Account group
 * renders a sign-in gate row instead of hiding the page behind auth. */
export default async function SettingsPage() {
  const user = await getCurrentUser();
  let profile = null;
  if (user) {
    const res = await fetchProfileAndStats({ requestHeaders: await headers() }).catch(() => null);
    if (res?.ok && res.data) {
      profile = res.data.profile;
    }
  }
  const accountInitial = user
    ? (profile?.displayName ?? profileFromUser(user).displayName)[0]?.toUpperCase()
    : undefined;

  return (
    <SettingsView
      initialProfile={profile}
      isAuthenticated={Boolean(user)}
      accountInitial={accountInitial}
    />
  );
}
