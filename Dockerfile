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

# Stage 3: Minimal single-container runtime
# Note: Typst CLI installation for P1 reader-mode PDF export can be added here
# via a release binary COPY stage without introducing headless Chromium.
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S newspaparr \
    && adduser -S -G newspaparr -h /config newspaparr \
    && mkdir -p /config /archive \
    && chown -R newspaparr:newspaparr /config /archive

COPY --from=go-builder /out/newspaparr /usr/local/bin/newspaparr

USER newspaparr
WORKDIR /config

ENV NEWSPAPARR_LISTEN_ADDR=:8080 \
    NEWSPAPARR_CONFIG_DIR=/config \
    NEWSPAPARR_ARCHIVE_DIR=/archive

VOLUME ["/config", "/archive"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8080/api/v1/health || exit 1

ENTRYPOINT ["/usr/local/bin/newspaparr"]
CMD ["serve"]
