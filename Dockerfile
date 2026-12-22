# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/vpspanel ./cmd/panel

FROM alpine:3.20
RUN apk add --no-cache ca-certificates docker-cli docker-cli-compose tzdata \
    && mkdir -p /data

COPY --from=builder /out/vpspanel /usr/local/bin/vpspanel

ENV PANEL_BIND=0.0.0.0 \
    PANEL_PORT=8090 \
    DATA_DIR=/data \
    PROC_ROOT=/host/proc \
    APPS_DIR=/opt/apps \
    DOCKER_HOST=unix:///var/run/docker.sock

EXPOSE 8090

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:${PANEL_PORT}/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/vpspanel"]
