# syntax=docker/dockerfile:1

# Build stage
FROM golang:1.26-alpine AS builder

# Install build dependencies for SQLite
RUN apk add --no-cache gcc musl-dev sqlite-dev

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the application
RUN CGO_ENABLED=1 GOOS=linux go build -a -installsuffix cgo -o server ./cmd/server

# Production stage
FROM alpine:3.22

# Runtime dependencies for SQLite, plus su-exec so the entrypoint can drop root after fixing ownership.
RUN apk --no-cache add ca-certificates sqlite su-exec \
    && addgroup -S -g 10001 refity \
    && adduser -S -D -H -u 10001 -G refity refity

WORKDIR /app

# Copy the binary from builder
COPY --from=builder /app/server .
COPY docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN sed -i 's/\r$//' /usr/local/bin/docker-entrypoint.sh && chmod +x /usr/local/bin/docker-entrypoint.sh

# Create data directory
RUN mkdir -p /app/data /tmp/refity && chown refity:refity /app/data /tmp/refity

# Expose port
EXPOSE 5000

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s \
    CMD wget -q -O /dev/null "http://127.0.0.1:${PORT:-5000}/healthz" || exit 1

# The server runs as the unprivileged "refity" user (uid 10001). The entrypoint starts as root only to
# hand over /app/data, which volumes created by older images own as root, then drops privileges.
ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["./server"]
