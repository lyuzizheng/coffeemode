import { NextResponse } from "next/server";
import { defaultErrorStatus, type ErrorCode } from "@shared/errors";
import { getRequestId } from "@shared/request-id";

interface JsonErrorOptions {
  status?: number;
  message?: string;
  request?: { headers: Headers };
  requestId?: string;
}

/** Minimal Spec 0011 flat JSON error envelope for the remaining web-side boundaries. */
export function jsonError(code: ErrorCode, options?: JsonErrorOptions): NextResponse {
  const status = options?.status ?? defaultErrorStatus(code);
  const body: Record<string, unknown> = { error: code };
  if (options?.message !== undefined) body.message = options.message;
  if (status >= 500 || options?.request !== undefined || options?.requestId !== undefined) {
    body.request_id = options?.requestId ?? getRequestId(options?.request);
  }
  return NextResponse.json(body, { status });
}
