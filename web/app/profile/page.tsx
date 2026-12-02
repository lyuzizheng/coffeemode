import type { Metadata } from "next";
import { headers } from "next/headers";
import { getTranslations } from "next-intl/server";
import { fetchProfileAndStats } from "@/lib/api-client";
import { getCurrentUser } from "@/lib/auth/get-user";
import { profileFromUser } from "@/lib/auth/profiles";
import { ProfileView } from "@/components/profile/profile-view";

export const dynamic = "force-dynamic";

export async function generateMetadata(): Promise<Metadata> {
  const t = await getTranslations("profile");
  return {
    title: `${t("title")} · CafeMood`,
    robots: {
      index: false,
      follow: false,
    },
  };
}

export default async function ProfilePage() {
  const user = await getCurrentUser();

  let profile = null;
  let stats = null;

  if (user) {
    const res = await fetchProfileAndStats({ requestHeaders: await headers() }).catch(() => null);
    if (res?.ok && res.data) {
      profile = res.data.profile;
      stats = res.data.stats;
    }
  }

  const accountInitial = user
    ? (profile?.displayName ?? profileFromUser(user).displayName)[0]?.toUpperCase()
    : undefined;

  return (
    <ProfileView
      initialProfile={profile}
      initialStats={stats}
      isAuthenticated={Boolean(user)}
      accountInitial={accountInitial}
    />
  );
}
