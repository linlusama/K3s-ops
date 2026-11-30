FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS frontend
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS backend
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY backend/ ./
COPY --from=frontend /src/frontend/dist/ ./internal/webfs/web/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/k3s-ops-server ./cmd/server \
    && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/k3s-ops-passwd ./cmd/passwd

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && install -d -o 10001 -g 10001 -m 0700 /config /data
COPY --from=backend /out/ /usr/local/bin/
COPY deploy/entrypoint.sh /usr/local/bin/k3s-ops-entrypoint
COPY config/environments.seed.example.yaml config/servicecatalog.example.yaml /usr/share/k3s-ops/
ENV K3SOPS_CONFIG_DIR=/config \
    K3SOPS_DATA_DIR=/data
USER 10001:10001
EXPOSE 8080
HEALTHCHECK --start-period=70s --interval=30s --timeout=5s \
    CMD curl --fail --silent --max-time 4 http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/k3s-ops-entrypoint"]
CMD ["server"]
