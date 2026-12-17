# Build the frontend and embed it into the Go server.
FROM node:22-alpine AS web-builder
WORKDIR /src/web
RUN corepack enable && corepack prepare pnpm@12.29.0 --activate
COPY web/package.json web/pnpm-workspace.yaml web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.27.5-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X linkdeck/internal/version.Version=${VERSION}" -o /out/linkdeck ./cmd/linkdeck

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=go-builder /out/linkdeck /usr/local/bin/linkdeck
VOLUME ["/app/data"]
EXPOSE 8080
ENV LINKDECK_LISTEN_ADDR=0.0.0.0:8080 \
    LINKDECK_DATA_DIR=/app/data
ENTRYPOINT ["/usr/local/bin/linkdeck"]
