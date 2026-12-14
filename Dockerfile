# syntax=docker/dockerfile:1

# PREBUILT=true takes the binaries and the web bundle from the build context instead of building them. Layout:
#   $WEB_DIR/                       the web bundle (web/dist)
#   $BIN_DIR/<os>/<arch>/           swagger-aggregator, swagger-aggregator-web
# CI builds them once for all variants and platforms (job "build" in .github/workflows/ci.yml: prebuilt/web,
# prebuilt/<KUBERNETES>/linux/<arch>), and so does GoReleaser for releases (.goreleaser.yaml: web/dist, linux/<arch>).
# The default (false) builds everything here, e.g. for `docker compose build`.
ARG PREBUILT=false

# The build stages run on the build machine's platform ($BUILDPLATFORM) and cross-compile for the target: a multi-arch
# build then needs no emulation (QEMU made the arm64 Go build take ~19 min instead of ~3). The web bundle is the same for
# every platform and is built once.
FROM --platform=$BUILDPLATFORM oven/bun:1.4-alpine AS web-false
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
# PrimeVue 5 needs a licence key at runtime in the browser; it is not in the repository. Pass it at build time:
#   docker build --build-arg PRIMEVUE_LICENSE=... .   (docker compose reads it from PRIMEVUE_LICENSE in .env)
# Without it the UI works and shows a small "Invalid PrimeUI License" badge. The key ends up in the built JS (the
# licence allows that), so the image is as public as the UI is.
ARG PRIMEVUE_LICENSE=""
ENV VITE_PRIMEVUE_LICENSE=$PRIMEVUE_LICENSE
# vite only: vue-tsc cannot patch TypeScript under the Bun runtime (no Node in this image); typecheck runs in dev/CI.
RUN bun run bundle

FROM scratch AS web-true
ARG WEB_DIR=prebuilt/web
COPY ${WEB_DIR}/ /src/web/dist/

FROM web-${PREBUILT} AS web

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build-false
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY scripts/build-binaries.sh scripts/
COPY cmd/ cmd/
COPY internal/ internal/
# KUBERNETES=false builds the API without Kubernetes support (-tags nokubernetes): client-go and the Kubernetes API
# types are about 26 MB of the 31 MB API binary, and a Docker-only setup does not need them. The default (true) is the
# full API, which the Kubernetes manifests use. docker-compose.yml builds the small one.
ARG KUBERNETES=true
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH KUBERNETES=$KUBERNETES sh scripts/build-binaries.sh /out

FROM --platform=$BUILDPLATFORM alpine:3 AS build-true
ARG TARGETPLATFORM KUBERNETES=true
ARG BIN_DIR=prebuilt/${KUBERNETES}
COPY ${BIN_DIR}/${TARGETPLATFORM}/ /out/
# CI artifacts do not keep the executable bit.
RUN chmod 0755 /out/swagger-aggregator /out/swagger-aggregator-web

FROM build-${PREBUILT} AS build
# Optional: COMPRESS_BINARIES=best or =lzma packs both binaries with UPX (about -65 %), at the price of a slower start (~+0.08 s / +0.35 s),
# ~5 MB more RAM per process and binaries that some security scanners flag. Off by default.
# (not called UPX: UPX itself reads its options from an environment variable of that name)
ARG COMPRESS_BINARIES=""
RUN case "$COMPRESS_BINARIES" in \
      "") ;; \
      best) apk add -q --no-cache upx && upx -q --best /out/swagger-aggregator /out/swagger-aggregator-web ;; \
      lzma) apk add -q --no-cache upx && upx -q --best --lzma /out/swagger-aggregator /out/swagger-aggregator-web ;; \
      *) echo "COMPRESS_BINARIES must be empty, best or lzma" >&2; exit 1 ;; \
    esac
# Empty data directory for the built-in authentication (SQLite + session key); distroless has no mkdir.
RUN mkdir /out/data

# One image, two binaries: the API (default) and the static web server.
#   API: /swagger-aggregator        Web: /swagger-aggregator-web  (serves /web/dist, forwards /api)
FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/swagger-aggregator /swagger-aggregator
COPY --from=build /out/swagger-aggregator-web /swagger-aggregator-web
COPY --from=web /src/web/dist /web/dist
# Numeric owner as below. Mount a volume here to keep the users of auth=build_in across container re-creations.
COPY --from=build --chown=65532:65532 /out/data /data
# Numeric (distroless "nonroot" = 65532): Kubernetes runAsNonRoot cannot verify a named user.
USER 65532:65532
ENTRYPOINT ["/swagger-aggregator"]
