# Syntax=docker/dockerfile:1

# Stage 1: Frontend Builder (SvelteKit static build)
FROM node:22.17.0-alpine3.22 AS node-builder
WORKDIR /app/web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN npm ci
COPY web/ ./
RUN npm run check && \
    npm run test:unit && \
    npm run build && \
    if [ ! -f build/200.html ]; then echo "Error: web/build/200.html was not produced" >&2; exit 1; fi

# Stage 2: Go Builder (Pinned Go 1.26.1 alpine builder matching go.mod)
FROM golang:1.26.1-alpine3.22 AS go-builder
WORKDIR /src
ENV CGO_ENABLED=0 \
    GOOS=linux

RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Ensure clean internal/web/assets without stale host files or hashes
RUN rm -rf internal/web/assets && mkdir -p internal/web/assets

# Copy verified built frontend assets from node-builder
COPY --from=node-builder /app/web/build/ internal/web/assets/

RUN go build -ldflags="-s -w" -o /out/nodus ./cmd/nodus

# Stage 3: Minimal secure non-root runtime container (no Node, no compiler)
FROM alpine:3.21.3 AS runtime

RUN apk --no-cache add ca-certificates tzdata && \
    addgroup -g 10001 -S nodus && \
    adduser -u 10001 -S nodus -G nodus -h /data && \
    mkdir -p /data /mounts && \
    chown -R nodus:nodus /data /mounts && \
    chmod 0700 /data

WORKDIR /data

COPY --from=go-builder --chown=nodus:nodus /out/nodus /bin/nodus

USER nodus:nodus

VOLUME ["/data"]
EXPOSE 8080

ENTRYPOINT ["/bin/nodus"]
CMD ["--listen=0.0.0.0:8080", "--data-dir=/data", "--mounts-dir=/mounts"]
