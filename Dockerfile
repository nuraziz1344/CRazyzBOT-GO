# syntax=docker/dockerfile:1

FROM golang:1.26-bookworm AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -o /out/crazyzbot ./cmd/bot

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
		ca-certificates \
		tzdata \
		ffmpeg \
		imagemagick \
		libimage-exiftool-perl \
		python3 \
		webp \
        wget \
        curl \
	&& rm -rf /var/lib/apt/lists/* \
	&& wget -O /usr/local/bin/yt-dlp https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp \
	&& chmod a+rx /usr/local/bin/yt-dlp

WORKDIR /app

COPY --from=builder /out/crazyzbot /app/crazyzbot
COPY .env.example /app/.env.example

RUN mkdir -p /app/data/tmp \
	&& printf '%s\n' \
		'#!/bin/sh' \
		'set -eu' \
		'subcommand="${1:-}"' \
		'if [ -z "$subcommand" ]; then' \
		'  exec /usr/bin/convert' \
		'fi' \
		'shift' \
		'case "$subcommand" in' \
		'  convert) exec /usr/bin/convert "$@" ;;' \
		'  identify) exec /usr/bin/identify "$@" ;;' \
		'  *) exec /usr/bin/convert "$subcommand" "$@" ;;' \
		'esac' \
	> /usr/local/bin/magick \
	&& chmod +x /usr/local/bin/magick

ENV TZ=Asia/Jakarta
ENV LOG_LEVEL=warn

CMD ["/app/crazyzbot"]
