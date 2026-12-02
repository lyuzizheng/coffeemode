import { ImageResponse } from "next/og";
import { isValidUUID } from "@shared/uuid";
import { fetchPublicCafe } from "@/lib/api-client";
import { logError } from "@/lib/observability/server-log";
import { BACKGROUND_COLOR } from "@/lib/site";

/**
 * Dynamic og:image fallback (artifact §4): for cafes without a gallery photo,
 * the social card is a flat background-colored card with the cup glyph and the
 * cafe name — designed, not broken. generateMetadata points here only when
 * no gallery card exists; cafes with photos use the first gallery card directly.
 */
const INK = "#261a14"; // --foreground (light)
const MUTED = "#5f524c";

export async function GET(
  request: Request,
  { params }: { params: Promise<{ id: string }> },
) {
  const { id } = await params;
  if (!isValidUUID(id)) {
    return new Response("Not found", { status: 404 });
  }

  let cafeName: string | null = null;
  try {
    const res = await fetchPublicCafe(id, { requestHeaders: request.headers });
    if (res.status === 429) {
      return new Response("Too many requests", { status: 429 });
    }
    if (res.ok && res.data) {
      cafeName = res.data.name;
    } else if (res.status >= 500) {
      return new Response("Internal error", { status: 500 });
    }
  } catch (err) {
    logError({ route: "GET /cafes/[id]/og-image", request, error: err, status: 500 });
    return new Response("Internal error", { status: 500 });
  }
  if (!cafeName) {
    return new Response("Not found", { status: 404 });
  }

  return new ImageResponse(
    (
      <div
        style={{
          width: "100%",
          height: "100%",
          display: "flex",
          flexDirection: "column",
          alignItems: "center",
          justifyContent: "center",
          gap: "28px",
          background: BACKGROUND_COLOR,
        }}
      >
        {/* CoffeeIcon cup glyph, enlarged (16x16 viewBox at 4x). */}
        <svg
          width="64"
          height="64"
          viewBox="0 0 16 16"
          fill="none"
          stroke={MUTED}
          strokeWidth="1.5"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <path d="M3.5 5.5h8V9a3.5 3.5 0 0 1-3.5 3.5H7A3.5 3.5 0 0 1 3.5 9V5.5Z" />
          <path d="M11.5 6.5h1.25a1.75 1.75 0 0 1 0 3.5H11.5" />
        </svg>
        <div
          style={{
            display: "flex",
            fontSize: 56,
            fontWeight: 700,
            color: INK,
            textAlign: "center",
            padding: "0 80px",
            overflow: "hidden",
          }}
        >
          {cafeName}
        </div>
        <div style={{ display: "flex", fontSize: 28, color: "#b34917" }}>CafeMood</div>
      </div>
    ),
    { width: 1200, height: 630 },
  );
}
