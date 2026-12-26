# syntax=docker/dockerfile:1.7

# Stage 1: Compile Toonkit CSS via standalone Tailwind CSS v4 CLI (zero Node.js)
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS assets

ARG BUILDARCH
ARG TAILWIND_VERSION=v4.3.5

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    && rm -rf /var/lib/apt/lists/*

RUN case "${BUILDARCH}" in \
      amd64) TW_ARCH="x64" ;; \
      arm64) TW_ARCH="arm64" ;; \
      *) echo "Unsupported build arch: ${BUILDARCH}" && exit 1 ;; \
    esac \
    && curl -fsSL "https://github.com/tailwindlabs/tailwindcss/releases/download/${TAILWIND_VERSION}/tailwindcss-linux-${TW_ARCH}" \
       -o /usr/local/bin/tailwindcss \
    && chmod +x /usr/local/bin/tailwindcss

WORKDIR /app
COPY assets ./assets
COPY web/templates ./web/templates
RUN mkdir -p static \
    && tailwindcss -i assets/styles/site.css -o static/site.css --minify

# Stage 2: Generate code and cross-compile static pure-Go binary natively on $BUILDPLATFORM
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH
ARG TEMPL_VERSION=v0.3.1118
ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown

WORKDIR /app

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go install "github.com/a-h/templ/cmd/templ@${TEMPL_VERSION}"

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY cmd ./cmd
COPY ent ./ent
COPY internal ./internal
COPY migrations ./migrations
COPY web ./web
COPY static ./static
COPY --from=assets /app/static/site.css ./static/site.css

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    if [ -f ent/generate.go ]; then go generate ./ent; fi \
    && templ generate \
    && CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" go build \
       -tags nodynamic \
       -trimpath \
       -ldflags="-s -w -X github.com/ddervisis/ChapterCity/internal/version.Version=${VERSION} -X github.com/ddervisis/ChapterCity/internal/version.Commit=${COMMIT} -X github.com/ddervisis/ChapterCity/internal/version.BuildDate=${BUILD_DATE}" \
       -o /out/chaptercity ./cmd/chaptercity

# Stage 3: Minimal non-root distroless runtime
FROM gcr.io/distroless/static-debian12:nonroot AS runtime

ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown

LABEL org.opencontainers.image.title="Chapter City" \
      org.opencontainers.image.description="Self-hosted Servarr-style automation and library manager for Manga, Manhwa, Manhua, and Webtoons" \
      org.opencontainers.image.url="https://github.com/ddervisis/ChapterCity" \
      org.opencontainers.image.source="https://github.com/ddervisis/ChapterCity" \
      org.opencontainers.image.licenses="GPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.created="${BUILD_DATE}"

COPY --from=builder /out/chaptercity /usr/local/bin/chaptercity

EXPOSE 8080
USER nonroot:nonroot

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/chaptercity", "--healthcheck"]

ENTRYPOINT ["/usr/local/bin/chaptercity"]
