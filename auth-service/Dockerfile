# Standalone Better Auth service (BRAWUKA-1082, ADR-0011).
#
# Built from the Docker Official Node image plus the official `better-auth`
# npm package — no community auth image. CI builds this file once and both
# environments deploy the reviewed digest (BRAWUKA-1083 Option A).
#
# The base tag is major-pinned here; the release job pins the resolved digest
# in the deploy environment. Bump the tag deliberately, never floating.
FROM node:22-alpine

WORKDIR /app
ENV NODE_ENV=production

COPY package.json package-lock.json ./
RUN npm ci --omit=dev

COPY server.mjs ./
COPY src ./src

# Never run the auth process as root: it holds the signing secret and the
# database credential.
USER node
EXPOSE 3001

HEALTHCHECK --interval=10s --timeout=3s --retries=5 --start-period=10s \
  CMD wget -qO- http://127.0.0.1:3001/health >/dev/null || exit 1

CMD ["node", "server.mjs"]
