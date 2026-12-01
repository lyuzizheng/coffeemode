# Images Service (`service/images`)

Handles presigned R2 upload URL issuance with upload-intent binding, pure-Go WebP 3-variant image processing (`original`, `card` 400x300, `thumbnail` 200x200), concurrency-2 photo provisioning with transactional intent consumption and rollback compensation, post-commit attach re-stamping, and live-reference-gated unreferenced photo cleanup.

## Dependencies

- `dal/images`: Postgres `image_upload_intents` and `cafes.gallery` / `checkins.photos` reference queries.
- `integration/imageservice`: outbound HTTP client for the `image-service` Cloudflare Worker.
- Pure-Go image processing (`image/jpeg`, `image/png`, `golang.org/x/image/webp`, `golang.org/x/image/draw`, `github.com/HugoSmits86/nativewebp`) — no CGO or `libwebp` required.
