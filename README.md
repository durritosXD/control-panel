# VPS Panel (Phase 1)

A lightweight, self-hosted server & Docker control panel written in **Go + HTMX + SQLite**, designed to run comfortably inside a **1 vCPU / 1.9 GiB RAM** VPS and remain portable to any Linux VPS or home server via environment variables.

## Features (Phase 1)
- **Authentication & Hardening:** Single-admin login with **Argon2id** hashing, `HttpOnly` / `Secure` / `SameSite=Strict` sessions stored hashed in SQLite, synchronizer-token CSRF protection, per-IP login rate limiting, and strict CSP/security headers.
- **Live Host Telemetry (SSE):** CPU %, load averages, RAM/swap, uptime, and mounted disk usage (`/`, `/media`, or any paths in `MONITOR_PATHS`) streamed over Server-Sent Events.
- **Docker Container Management:** View all containers (`jellyfin`, `filebrowser`, `rem-bot`, etc.), start/stop/restart actions, and **live stdout/stderr log streaming** via the Docker Engine API (supports both `unix://` and `tcp://` `DOCKER_HOST`).
- **Docker Compose Stack Manager:** Auto-discovers projects inside `APPS_DIR` (`/opt/apps`), supports editing `docker-compose.yml` and `.env` (saved with mode `0600`), and runs allowlisted `docker compose` actions (`up -d`, `restart`, `pull`, `ps`, `down`) without a shell and with strict path-traversal checks.
- **Audit Log:** Tracks logins, container actions, stack edits, and Compose commands in SQLite (`./data/panel.db`).
- **Zero External Frontend Deps:** Vendored HTMX + embedded templates/CSS/JS compiled into a single static Go binary (`CGO_ENABLED=0`).

## Deploy on Your VPS (`/opt/apps/vpspanel`)

1. Copy this repo to `/opt/apps/vpspanel` (or pull the prebuilt image from GHCR via GitHub Actions so the VPS never compiles).
2. Create your `.env`:
   ```bash
   cd /opt/apps/vpspanel
   cp .env.example .env
   nano .env
   ```
   Either set `ADMIN_PASSWORD` in `.env` or leave it blank to use the first-run setup screen at `/login`.
3. Start the container (bound strictly to `127.0.0.1:8090`):
   ```bash
   docker compose up -d
   ```
4. Add `Caddyfile.snippet` to `/etc/caddy/Caddyfile`, validate, and reload Caddy:
   ```bash
   sudo caddy validate --config /etc/caddy/Caddyfile
   sudo systemctl reload caddy
   ```
5. Visit `https://panel.shanmugakrishnan.in`.

## Using on Any Other VPS / Home Server

Everything host-specific is controlled via `.env`:
- `SERVER_LABEL` — hostname/label shown in the UI
- `APPS_DIR` — root folder of your Compose stacks (e.g., `/srv/apps` or `/home/pi/docker`)
- `MONITOR_PATHS` — comma-separated mount points to track (e.g., `/,/mnt/data`)
- `DOCKER_HOST` — `unix:///var/run/docker.sock` or `tcp://docker-socket-proxy:2375`
- `COOKIE_SECURE` — `true` behind HTTPS reverse proxy, `false` only for local HTTP testing

## Local Development (Windows / macOS / Linux)

```powershell
$env:COOKIE_SECURE="false"
$env:DATA_DIR="./data"
$env:APPS_DIR="f:\some-test-apps"
go run ./cmd/panel
```
Then open `http://127.0.0.1:8090`.
