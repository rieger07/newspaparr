# Stage 1: Build embedded React/Vite SPA
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json* ./
RUN npm ci || npm install
COPY web/ ./
RUN npm run build

# Stage 2: Build static Go binary
FROM golang:1.27-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/newspaparr ./cmd/newspaparr

# Stage 3: Download static Typst binary for reader-mode PDF export
FROM alpine:3.21 AS typst-downloader
ARG TARGETARCH
ARG TYPST_VERSION=0.15.1
RUN apk add --no-cache curl xz \
    && case "${TARGETARCH}" in \
        amd64) TYPST_ARCH="x86_64-unknown-linux-musl" ;; \
        arm64) TYPST_ARCH="aarch64-unknown-linux-musl" ;; \
        *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac \
    && mkdir -p /tmp/typst /out \
    && curl -fsSL "https://github.com/typst/typst/releases/download/v${TYPST_VERSION}/typst-${TYPST_ARCH}.tar.xz" \
        | xz -d \
        | tar -x -C /tmp/typst --strip-components=1 \
    && mv /tmp/typst/typst /out/typst \
    && chmod +x /out/typst

# Stage 4: Minimal single-container runtime
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata su-exec \
    && mkdir -p /config /archive

COPY --from=go-builder /out/newspaparr /usr/local/bin/newspaparr
COPY --from=typst-downloader /out/typst /usr/local/bin/typst
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod +x /usr/local/bin/docker-entrypoint.sh

WORKDIR /config

ENV PUID=1000 \
    PGID=1000 \
    NEWSPAPARR_LISTEN_ADDR=:8080 \
    NEWSPAPARR_CONFIG_DIR=/config \
    NEWSPAPARR_ARCHIVE_DIR=/archive

VOLUME ["/config", "/archive"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/api/v1/health || exit 1

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
CMD ["serve"]
