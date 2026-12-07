# Stage 1: Bundle Datastar v1, UI5 Web Components, and Google Chart via esbuild
FROM node:20-alpine AS assets
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/build.mjs ./
COPY web/src ./src
RUN node build.mjs

# Stage 2: Build static self-contained Go binary with embedded assets
FROM golang:1.26-alpine AS builder
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=auto
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=assets /src/internal/static/dist ./internal/static/dist
RUN go tool qtc -dir internal/web && go build -trimpath -ldflags="-s -w" -o /out/fin ./cmd/fin

# Stage 3: Minimal non-root runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S fin && adduser -S -G fin fin \
 && mkdir -p /data /app/testdata \
 && chown -R fin:fin /data /app

COPY --from=builder /out/fin /usr/local/bin/fin
COPY --chown=fin:fin testdata /app/testdata

USER fin
WORKDIR /app
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/fin"]
CMD ["-addr", "0.0.0.0:8080", "-db", "/data/fin.db", "-samples", "/app/testdata"]
