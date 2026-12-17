# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder

WORKDIR /src

ARG GOPROXY=https://proxy.golang.org,direct

ENV GOTOOLCHAIN=auto \
    GOPROXY=${GOPROXY} \
    CGO_ENABLED=0

RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN go build -trimpath -ldflags="-s -w" -o /out/fluxgate ./cmd/fluxgate && \
    go build -trimpath -ldflags="-s -w" -o /out/mock-upstream ./cmd/mock-upstream

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata && \
    mkdir -p /app/data/wal /app/configs

WORKDIR /app

COPY --from=builder /out/fluxgate /app/fluxgate
COPY --from=builder /out/mock-upstream /app/mock-upstream
COPY configs/config.example.yaml /app/configs/config.example.yaml

EXPOSE 8080 19090

ENTRYPOINT ["/app/fluxgate"]
