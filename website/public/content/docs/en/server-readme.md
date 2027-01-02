# ModernChat Server

Go backend (Gin + GORM + MySQL + gorilla/websocket). API contracts: [docs/backend/后端需求规格.md](../docs/backend/后端需求规格.md).

## Dependencies

- Go: per the `go` directive in `go.mod` (the current dependency chain requires 1.26+)
- MySQL 8.0 (utf8mb4)

> Production must set `JWT_SECRET` (release mode refuses to start without it) and `FRONTEND_URL` (WS Origin whitelist + recovery links).

## Running in ten minutes

```bash
# 1. Start MySQL (Docker example)
docker run -d --name modernchat-mysql \
  -e MYSQL_ROOT_PASSWORD=root -e MYSQL_DATABASE=modernchat \
  -p 3306:3306 mysql:8.0

# 2. Configure
cd server
cp .env.example .env       # the default DSN matches the Docker MySQL above

# 3. Run (dev: AutoMigrate creates tables)
go run ./cmd/server        # listens on :8080

# 4. Verify
curl http://localhost:8080/api/health    # {"status":"ok"}
curl http://localhost:8080/api/version   # {"version":"dev","commit":"unknown",...}
```

Frontend integration: `cd web && npm run dev` (Vite proxies `/api` and `/ws` to `:8080`).
The first registered account automatically becomes the site admin, with access to the frontend's `/admin` (user management / global plugin takedown).

## Configuration

All environment variables are listed in [`.env.example`](.env.example); the key ones:

| Key | Notes |
|---|---|
| `JWT_SECRET` | ≥32 bytes; release mode refuses to start without it; **changing it makes secretbox-encrypted SMTP / SES / Redis / object storage credentials undecryptable** |
| `FRONTEND_URL` | frontend origins, comma-separated; used for the WS Origin whitelist, CORS and recovery links |
| `MIN_CLIENT_VERSION` | minimum client version (e.g. `0.2.0`); `GET /api/client/version` uses it to prompt upgrades, empty = no limit |
| `MIGRATE` | `true` = versioned SQL from `migrations/` (prod, `ExpectedVersion=52`); `false` = AutoMigrate (dev) |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` / `DB_CONN_MAX_LIFETIME_MINUTES` | DB pool (defaults 200 / 50 / 60min); the sum across instances must stay within MySQL's `max_connections` budget |
| `PLUGIN_MAX_SIZE` | plugin file cap, default 1MB |
| `LOG_DIR` | log directory, default `logs` (relative to the working directory); empty = stdout only |
| `LOG_RETAIN_DAYS` | log retention days, default **15**; expired files auto-deleted |
| `REDIS_ADDR` / `REDIS_PASSWORD` / `REDIS_DB` | optional. When set, rate limiting uses a Redis shared quota (multi-instance) and ban / session revocation / logout-others are broadcast to all instances over Redis Pub/Sub (`mc:ws:kick`); **on connection failure it falls back to the in-memory limiter + single-instance kicks with a WARN log**, startup unaffected. Message outbox fan-out still runs on a single instance (see ADR-0001) |
| `SMTP_*` / `MAIL_PROVIDER` | three mail transports: `smtp` (default, port `465` implicit TLS / `587` STARTTLS; QQ/163 need an **auth code** and `SMTP_FROM` must equal `SMTP_USER`), `api` (`MAIL_API_URL/MAIL_API_KEY`), `ses` (Tencent Cloud SDK, `MAIL_SES_SECRET_ID/SECRET_KEY/REGION/TEMPLATE_ID/RESET_TEMPLATE_ID`; **Hong Kong servers set `REGION=ap-hongkong`**, with separate verification and reset templates using `code` / `token`). When unset, recovery links print to logs |
| `LOG_RESET_LINK` | whether the full reset link is written to logs when SMTP is not configured; defaults to `false` in release mode (a usable token in logs is an account-takeover entry point) |
| `DATA_DIR` | upload directory, default `data`; images / voice / video / group files land in `DATA_DIR/uploads/<year>/<month>/`. With S3-compatible object storage configured in the admin console, new files go to the bucket and this directory only serves legacy URLs |
| `TRUSTED_PROXIES` | trusted reverse-proxy CIDRs, default `127.0.0.1,::1`; an explicit empty string = trust no proxy |
| `METRICS_TOKEN` | when non-empty, `/api/metrics` requires a Bearer token |
| `BACKUP_DIR` / `BACKUP_INTERVAL_HOURS` / `BACKUP_RETAIN` / `MYSQLDUMP_PATH` | database backup directory / automatic interval (0 = off) / number of copies retained / mysqldump path |
| `VAPID_PUBLIC_KEY` / `VAPID_PRIVATE_KEY` / `VAPID_SUBJECT` | Web Push (optional); enabled only when both keys are configured |
| `WEB_UPDATE` / `RELEASE_API_URL` / `RELEASE_DL_URL` | site-admin console online-update switch and GitHub Release update source (written by `install.sh`); when both are empty they are derived from `RELEASE_REPO_GITHUB` (or the default official repo); the update channel (Stable / Beta prerelease) is persisted in `DATA_DIR/logs/update-channel` |
| `RELEASE_REPO_GITHUB` / `GITHUB_TOKEN` | repo hosting the releases (owner/repo) and an optional GitHub API token (raises the 60/hour anonymous API limit); see `server/.env.example` |
| `SSO_SITE_URL` / `SSO_APP_BASE` / `SSO_HUB_URL` / `SSO_CLIENT_ID` / `SSO_CLIENT_SECRET` | unified login (aggregated login center); enabled only when all are set, see `api/auth/sso.go` |
| `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL` / `AI_TIMEOUT_SECONDS` / `AI_ALLOW_PRIVATE` | OpenAI-compatible AI gateway (enabled only when the first three are set), used by `/api/ai/chat` and the Agent runtime |
| `AGENTD_ADDR` / `AGENTD_TOKEN` / `AGENTD_TIMEOUT_SECONDS` | standalone Agent WASM tool sandbox process (`cmd/agentd`); without it `sandbox_echo` is unavailable, built-in tools still work |
| `MCP_SERVERS` | MCP external tool source JSON (≤64KB, every server needs `allowedHosts`); tools are discovered at startup, restart required after edits |
| `SITE_URL` / `E2EE_MASTER_KEY` / `E2EE_MASTER_KEY_PREVIOUS` | Base URL for `{{siteUrl}}` in mail templates (falls back to first `FRONTEND_URL`); escrowed E2EE key master key (derived from `JWT_SECRET` when unset) and rotation key ring |
| `STUN_SERVER` / `TURN_SERVER` / `TURN_USER` / `TURN_PASS` | STUN and static TURN relay for voice / video calls (optional; admin settings take precedence); TURN credentials are only delivered via authenticated `/api/call/config` |
| `VOICE_GW_URL` / `VOICE_GW_SECRET` / `SFU_URL` | Voice credential gateway (short-lived TURN credentials) and video SFU URL (`wss://...`, shares `JWT_SECRET` for room tokens); both can be overridden in admin call settings |

## Logs

- **Dual channel**: stdout (for containers/service managers) plus `logs/app-YYYYMMDD.log` (auto-switched daily, append-only).
- **Auto cleanup**: once at startup, then hourly; only deletes `app-*.log` files in that directory older than `LOG_RETAIN_DAYS` (default 15 days) — nothing else is touched.
- **Level conventions**:
  - `info`: business actions (register, login success, friend relation changes, conversation create/join/leave/transfer, plugin install/upgrade/enable/disable/uninstall, message recall)
  - `warn`: security & anomaly signals (login failures, bans, rate-limit hits, WS Origin refusals, WS auth failures, Redis fallback, slow requests >500ms, 4xx requests)
  - `error`: server faults (5xx requests, DB write failures)
  - `debug`: message persistence metadata (conv/msg/sender/length)
- **Privacy boundaries**: no passwords, tokens, or message contents; login failures log only the username & IP.
- Query examples:

```bash
# See what user 42 did today
grep '"uid":42' logs/app-$(date +%Y%m%d).log | jq -r '.msg + " " + (.path // "")'

# Rate limiting / security events
grep -E '"level":"WARN"' logs/app-*.log | jq -r 'select(.msg=="rate limited") | .key'
```

Startup reads a same-directory `.env` (gitignored); real environment variables win over `.env`.
The startup log states the active limiter: `rate limiting backed by redis` or `redis unavailable, falling back to in-memory limiter`.

## Production Deployment

1. Env vars: `JWT_SECRET`, `DB_DSN`, `GIN_MODE=release`, `MIGRATE=true`, `FRONTEND_URL`
2. Tables: `MIGRATE=true` runs `migrations/` at startup (or the golang-migrate CLI manually)
3. Build: `go build -o modernchat-server ./cmd/server` (version injection below)
4. Nginx: see `../deploy/nginx.conf.example` (`/api` proxy + `/ws` upgrade)
5. Shutdown: `SIGTERM` drains connections within 10s

### Version injection & upgrades

Versions are injected at build time to verify upgrades:

```bash
go build -trimpath \
  -ldflags "-X github.com/modern-day-team/modern-chat-new/server/internal/version.Version=$(git describe --tags --always) \
            -X github.com/modern-day-team/modern-chat-new/server/internal/version.Commit=$(git rev-parse --short HEAD) \
            -X github.com/modern-day-team/modern-chat-new/server/internal/version.BuildTime=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o modernchat-server ./cmd/server
```

Day-to-day upgrades need no hand-typing: run `../scripts/update.sh` from the repo root (pull the remote repo → build both ends → restart; see the root README).

## Testing

```bash
go test ./...                          # unit tests (manifest/SSRF/rate limit/validation/frame utils/agent/mcp etc.)
go test -tags integration ./tests/integration/ -count=1   # integration tests: needs local MySQL (reads DB_DSN, default local 3306)
go vet ./... && gofmt -l .             # static checks
```

Integration coverage: register (first registrant = site admin) → friend apply/accept → direct-chat idempotency → WS send/receive → `clientMsgId` resend idempotency → read receipts → recall → unread → groups/join/members → ban & kick → plugin upload/same-name upgrade/code serving/SSRF refusal/global takedown; plus outbox dead-letter/replay, E2EE zero-plaintext assertion, Agent run/approval/audit chain and other recent flows.

> **Pitfall**: integration tests now **fail by default** when no MySQL is reachable (also fail when `DB_DSN` / `CI` is set but the server is unreachable); only an explicit `MC_ALLOW_DB_SKIP=true` makes them `t.Skip`. Never use it to fake a green run — the script below detects and warns about skips.

### Coverage (unit + integration merged)

```bash
# Linux / macOS / Git Bash (in server/)
DB_DSN='root:password@tcp(127.0.0.1:3306)/modernchat_test?charset=utf8mb4&parseTime=True&loc=Local' ../scripts/coverage.sh

# HTML report
go tool cover -html=cover.out -o coverage.html
```

Key points:
- Create the integration DB first: `CREATE DATABASE modernchat_test CHARACTER SET utf8mb4;`
- Coverage must use `-coverpkg=./internal/...` to name measured packages, otherwise `go test ./...` only reports "each package's own unit tests" (store/handler falsely show 0%)
- Take the baseline from the actual `scripts/coverage.sh` output (no hard-coded percentage; integration tests need local MySQL, so missing DB lowers the numbers significantly)
- Thinnest are `handler` (mostly covered by integration tests) and `logx` (log rotation, filesystem-bound)

## Structure

```
cmd/server/main.go        entry: config → db → hub → router → graceful shutdown
cmd/agentd/main.go        standalone Agent WASM tool sandbox process (HTTP + AGENTD_TOKEN)
cmd/wsbench/main.go       10k-connection WS baseline tool
internal/config           env parsing
internal/version          build version (ldflags injection)
internal/model            GORM models + response views (ConversationView / PluginView etc.)
internal/store            data access (user/friend/conversation/message/moderation/plugin/setting/push/e2ee/agent/outbox…)
                          + migrations runner (RunMigrations) + secretbox (AES-GCM) + Redis
internal/api/<domain>     HTTP transport, split by domain:
                          auth / admin / chat / plugin / upload / site / user / migrate
internal/httpx            shared HTTP helpers (fail/bind/parse/validate/notifier)
internal/middleware       logger / jwt / ban / admin / limiter / maintenance / guard / cors
internal/ws               hub(64 shards) / serve(handshake+read-write pumps, 64KB uplink) / dispatch / presence / outbox / agent / call (1:1 + group voice, call records, connection details)
internal/sfutoken         short-lived SFU room token signing (bound to callId + user, HMAC via JWT_SECRET)
internal/voicegw          voice credential gateway client (TURN credentials)
internal/agentd           client for the standalone sandbox process
internal/agenttool        Agent tool registry and OpenAI tool_calls parser
internal/mcp              MCP Streamable HTTP client (tools/list / tools/call)
internal/cluster          Redis Pub/Sub cross-instance bus (kicks / presence)
internal/bounded          bounded async queue (server plugin events and jobs)
internal/plugin           user plugin manifest / esbuild transpile / URL fetch (SSRF: per-hop public-IP checks)
internal/serverplugin     server plugin runtime (JSON manifest / WASM)
internal/service          mailer / storage (local + S3) / push / backup / updater
internal/logx metrics     log rotation / Prometheus metrics
internal/router           all routes & middleware wiring
migrations/               versioned SQL (0001_init … 0052_call_quota_video, ExpectedVersion=52)
tests/integration/        integration tests (//go:build integration)
Dockerfile                multi-stage build (incl. migrations; multi-arch cross-compile via BUILDPLATFORM)
```

## Contract with the frontend

- JSON fields always camelCase; times ISO8601 UTC
- REST request/response shapes: `docs/backend/后端需求规格.md` §3.2 (item-by-item aligned with the `web/src/api/` interface layer, barrel `@/api`)
- WS frames: `web/src/types/proto.ts`'s `ClientFrame` / `ServerFrame` (kept in sync with the `contracts/ws-frames.json` gold sample)
- Errors are always `{"error": "<Chinese message>"}`; 401 makes the frontend jump to login
- Plugin upload / URL install returns `X-Plugin-Updated: true` on a same-name hit (upgrade overwrite)
- Attachments: login is required for `GET /uploads/**` (`Authorization: Bearer` or the same-origin `mc_auth` cookie); directory listing is 404; `Cache-Control: private, max-age=3600` plus `nosniff`; in S3 mode new files are served by the bucket/CDN, with access control delegated there
- WS: the handshake accepts `?token=` and falls back to the `mc_auth` cookie; **every frame** re-checks ban status and `token_version` before routing, and a failure returns an `error` frame and closes the connection
