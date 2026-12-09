# syntax=docker/dockerfile:1
# Stage 1 — Build static Go binary
FROM docker.io/library/golang:1.27-alpine@sha256:cf2fc05a29c7c40e7e14c6528ed5ca016d2b82daa1104c8004d9679589c7ed4d AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG TARGETARCH

RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} \
    go build \
      -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/fathom \
      ./cmd/fathom

# Stage 2 — Minimal non-root runtime
FROM docker.io/library/alpine:3.21@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab

ARG SKIP_BUILD_GEO=0
ARG GEO_DATABASE_URL=https://raw.githubusercontent.com/GitSquared/node-geolite2-redist/master/redist/GeoLite2-City.tar.gz

RUN apk add --no-cache ca-certificates tzdata && \
    adduser -D -u 1000 -h /home/fathom fathom && \
    mkdir -p /data/geo /usr/local/share/fathom/geo && \
    if [ "$SKIP_BUILD_GEO" != "1" ]; then \
      tmpdir=$(mktemp -d) && \
      wget -qO "$tmpdir/geo.tar.gz" "$GEO_DATABASE_URL" && \
      tar -xzf "$tmpdir/geo.tar.gz" -C "$tmpdir" && \
      mmdb=$(find "$tmpdir" -name 'GeoLite2-City.mmdb' -type f | head -n1) && \
      test -n "$mmdb" && \
      mv "$mmdb" /usr/local/share/fathom/geo/GeoLite2-City.mmdb && \
      chmod 0644 /usr/local/share/fathom/geo/GeoLite2-City.mmdb && \
      rm -rf "$tmpdir"; \
    fi && \
    chown -R fathom:fathom /data /usr/local/share/fathom/geo

VOLUME ["/data"]

WORKDIR /home/fathom

COPY --from=builder /out/fathom /usr/local/bin/fathom
COPY LICENSE NOTICE /usr/local/share/fathom/

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://localhost:8080/healthz || exit 1

USER fathom

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/fathom"]
