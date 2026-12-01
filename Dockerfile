# Stage 1: Build Vue 3 SPA
FROM node:22-alpine AS frontend-builder
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# Stage 2: Build Go backend with embedded frontend
FROM golang:1.25-alpine AS backend-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend-builder /src/internal/api/web/dist ./internal/api/web/dist
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /dockvault .

# Stage 3: Minimal Linux runtime
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata tar zstd gzip curl
WORKDIR /app
COPY --from=backend-builder /dockvault /app/dockvault

ENV PORT=8090 \
    DATA_DIR=/app/data \
    TEMP_DIR=/app/tmp \
    TZ=Asia/Shanghai

VOLUME ["/app/data", "/app/tmp"]
EXPOSE 8090

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8090/api/health || exit 1

ENTRYPOINT ["/app/dockvault"]
