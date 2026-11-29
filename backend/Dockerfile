# syntax=docker/dockerfile:1
#
# Build image for the OpenDeploy dashboard binary.
#
# NOTE: This Dockerfile is for BUILDING/PACKAGING the WebEl binary only.
# WebEl deployments themselves run in LXD containers managed by the host
# (nginx + LXD are host services). Docker is NOT required to deploy apps.
#
# Build from the repository root:
#   docker build -f backend/Dockerfile -t opendeploy:local .

# ---------- Stage 1: Next.js static export ----------
FROM node:20-alpine AS frontend
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./frontend/
RUN cd frontend && (npm ci || npm install)
COPY frontend/ ./frontend/
# next.config.js sets output: 'export' -> frontend/out
RUN cd frontend && npx next build

# ---------- Stage 2: Go binary with embedded frontend ----------
FROM golang:1.25-alpine AS backend
WORKDIR /src
COPY backend/go.mod backend/go.sum ./backend/
RUN cd backend && go mod download
COPY backend/ ./backend/
# Replace the checked-in export with the freshly built one so go:embed
# always packages the current UI.
RUN rm -rf ./backend/static/frontend && mkdir -p ./backend/static/frontend
COPY --from=frontend /src/frontend/out/ ./backend/static/frontend/
RUN cd backend && CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/opendeploy ./cmd/opendeploy

# ---------- Stage 3: runtime (dashboard only) ----------
FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata
COPY --from=backend /out/opendeploy /usr/local/bin/opendeploy
RUN mkdir -p /etc/opendeploy /var/lib/opendeploy /var/log/opendeploy /var/www/opendeploy
COPY backend/config.example.yaml /etc/opendeploy/config.yaml
EXPOSE 3000
ENTRYPOINT ["/usr/local/bin/opendeploy"]
CMD ["--config", "/etc/opendeploy/config.yaml"]
