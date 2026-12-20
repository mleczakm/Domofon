# Static binary (pure-Go SQLite), templates and assets embedded.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -tags nodynamic -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/domofon ./cmd/domofon

FROM alpine:3
RUN apk add --no-cache ca-certificates tzdata && adduser -D -u 1000 domofon && mkdir -p /data && chown domofon /data
COPY --from=build /out/domofon /usr/local/bin/domofon
USER domofon
ENV ADDR=:8080 DATABASE_PATH=/data/domofon.db APP_ENV=production
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["domofon"]
CMD ["serve"]
