# ==================================================================
# STAGE 1 : BUILD
# ==================================================================
FROM golang:1.26.12-alpine AS builder

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /app

# Force invalidation du cache Docker quand les dépendances changent
ARG CACHEBUST=1
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Binaire statique (pas de dépendances libc dynamiques)
RUN CGO_ENABLED=0 GOOS=linux go build -a -installsuffix cgo -o ./bin/api ./cmd/api

# ==================================================================
# STAGE 2 : RUNTIME
# ==================================================================
FROM alpine:3.21

# 🆕 PR-10 FIX : Mise à jour ciblée de busybox pour corriger la vulnérabilité CVE-2026-140044 détectée par Trivy
RUN apk --no-cache add ca-certificates tzdata && \
    apk --no-cache upgrade busybox

# UID 10001 déterministe (K8s runAsUser)
RUN adduser -D -u 10001 -s /bin/sh goshop

WORKDIR /app

COPY --from=builder --chown=goshop:goshop /app/bin/api .

RUN chmod 555 api

RUN mkdir -p /app/uploads && chown -R goshop:goshop /app/uploads

USER goshop

EXPOSE 8080

# HEALTHCHECK aligné avec docker-compose.yml (/health/live)
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD wget --no-verbose --tries=1 --spider http://localhost:8080/health/live || exit 1

CMD ["./api"]