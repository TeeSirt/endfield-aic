# syntax=docker/dockerfile:1

FROM golang:1.24-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY LICENSE ./LICENSE
COPY cmd ./cmd
COPY internal ./internal

ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/endfield-aic ./cmd/endfield-aic \
    && mkdir -p /out/licenses/third-party \
    && cp LICENSE /out/licenses/LICENSE \
    && CRON_DIR="$(go list -m -f '{{.Dir}}' github.com/robfig/cron/v3)" \
    && cp "${CRON_DIR}/LICENSE" /out/licenses/third-party/robfig-cron-LICENSE

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 1000 -h /app app \
    && mkdir -p /data /config \
    && chown -R app:app /data /app

ENV TZ=Asia/Taipei
ENV ENDFIELD_CONFIG=/config/config.json
ENV ENDFIELD_DATA_DIR=/data

WORKDIR /app
COPY --from=builder /out/endfield-aic /usr/local/bin/endfield-aic
COPY --from=builder /out/licenses /usr/share/licenses/endfield-aic

USER app
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/endfield-aic"]
CMD ["daemon"]
