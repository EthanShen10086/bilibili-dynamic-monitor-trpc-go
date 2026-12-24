FROM golang:1.26.12-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/monitor ./cmd/monitor

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata wget && adduser -D -u 10001 monitor && mkdir -p /app/var && chown monitor:monitor /app /app/var
COPY --from=build /out/monitor /usr/local/bin/monitor
COPY config.yaml trpc_go.yaml /app/
RUN chown monitor:monitor /app/config.yaml /app/trpc_go.yaml
USER 10001:10001
WORKDIR /app
EXPOSE 19039
HEALTHCHECK --interval=30s --timeout=3s --start-period=20s --retries=3 \
  CMD wget -q -O- http://127.0.0.1:19039/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/monitor", "--root", "/app", "run"]
