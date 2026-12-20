FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/monitor ./cmd/monitor

FROM alpine:3.22
RUN apk add --no-cache ca-certificates wget
COPY --from=build /out/monitor /usr/local/bin/monitor
COPY config.yaml trpc_go.yaml /app/
WORKDIR /app
EXPOSE 19039
HEALTHCHECK --interval=30s --timeout=3s --start-period=20s --retries=3 \
  CMD wget -q -O- http://127.0.0.1:19039/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/monitor", "--root", "/app", "run"]
