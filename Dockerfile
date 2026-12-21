FROM golang:1.26-alpine AS builder

WORKDIR /src

ARG VERSION=dev

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/onepace ./cmd/onepace \
    && mkdir -p /out/app/data /out/app/meta /out/app/catalog /out/app/static \
    && for d in data meta catalog static; do \
        if [ -d "$d" ]; then cp -a "$d/." "/out/app/$d/"; fi; \
    done

FROM alpine:3.21 AS runtime

RUN apk add --no-cache ca-certificates \
    && addgroup -g 10001 -S onepace \
    && adduser -u 10001 -G onepace -S -D -H onepace

WORKDIR /app

COPY --from=builder /out/onepace /usr/local/bin/onepace
COPY --chown=10001:10001 --from=builder /out/app /app

ENV PORT=8080 \
    HOST=0.0.0.0 \
    DATA_DIR=/app

EXPOSE 8080

USER 10001:10001

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD wget -qO- "http://127.0.0.1:${PORT}/healthz" || exit 1

ENTRYPOINT ["onepace"]
CMD ["serve"]
