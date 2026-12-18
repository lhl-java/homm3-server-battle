FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/homm3-battle ./cmd/battle

FROM alpine:3.20
RUN adduser -D -u 10001 appuser && mkdir -p /app/config && chown -R appuser:appuser /app
WORKDIR /app
COPY --from=builder /out/homm3-battle /app/homm3-battle
USER appuser
EXPOSE 8090
ENTRYPOINT ["/app/homm3-battle"]
