# All three base images are pinned tag@digest: a tag is mutable, so without the
# digest a rebuild of an identical commit can silently pull different bits.
# Renovate keeps both halves current (docker:pinDigests in renovate.json).
#
# The two build stages are pinned to $BUILDPLATFORM (the machine doing the
# build) instead of running once per target architecture. The frontend output
# is plain JS/CSS and identical on every architecture, and Go cross-compiles
# natively, so nothing here needs to run under QEMU emulation. That is what
# makes the multi-arch release build fast: building the arm64 image used to run
# `npm ci`, the vite build and the Go compile through an emulated arm64 CPU.
# Keep it that way: a `RUN` in the final stage executes on the TARGET
# architecture and would bring the emulation (and the slow build) back.
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:86e5f875d14818ce8131f24a3e8936c20694140045b8f03b645e60534852424e AS frontend
WORKDIR /app/frontend
# .npmrc comes along explicitly (package*.json doesn't glob it) so the image
# build honours ignore-scripts=true exactly like CI and local installs do —
# otherwise `npm ci` here would still run every dependency's install hooks.
COPY frontend/package*.json frontend/.npmrc ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:cf2fc05a29c7c40e7e14c6528ed5ca016d2b82daa1104c8004d9679589c7ed4d AS backend
# Set by buildx for the architecture the image is being built FOR.
ARG TARGETOS
ARG TARGETARCH
WORKDIR /app
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags="-s -w" -o /out/server ./cmd/server && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags="-s -w" -o /out/importer ./cmd/importer && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags="-s -w" -o /out/migrate-avatars ./cmd/migrate-avatars

# static-debian13, not -debian12: the Debian release is part of the repository
# *name*, not the tag, so Renovate structurally cannot bump it — debian12 would
# sit here indefinitely on an ever-slower rebuild cadence. Both are pure static
# bases (CA certs + tzdata, no libc) and the binaries are CGO_ENABLED=0, so the
# switch is transparent to the app.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=frontend /app/frontend/dist /app/dist
COPY --from=backend /out/server /app/server
COPY --from=backend /out/importer /app/importer
COPY --from=backend /out/migrate-avatars /app/migrate-avatars
WORKDIR /app
# Stated explicitly rather than inherited from the :nonroot tag: with only the
# tag carrying it, a base-image change would silently ship a root container.
# 65532 is distroless' nonroot user, and matches runAsUser/runAsGroup in the
# Helm chart's securityContext.
USER 65532:65532
EXPOSE 8080
ENV STATIC_DIR=/app/dist
ENTRYPOINT ["/app/server"]
