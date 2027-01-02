# ModernChat Ops Manual

> For **deployment & maintenance**: environment variables, deployment shapes, backup & upgrade, logs, troubleshooting.
> API contracts: [后端需求规格.md](后端需求规格.md); frontend: [前端技术方案.md](前端技术方案.md).

---

## 1. Deployment Shape

**Technical premises**: single-instance self-hosting. MySQL 8.0 is the only required dependency; Redis (shared rate-limit quota + cross-instance kick broadcast) and SMTP (password-recovery emails) are **optional** and degrade gracefully when absent. Multi-instance deployments need Redis: rate-limit quotas are shared and bans/single-device sign-outs are broadcast instantly via Pub/Sub to every instance (see `REDIS_ADDR` in §2.1). Online presence is still in-process only and is not aggregated across instances (phase-two boundary in the design doc §9.5).

> **Message delivery is still single-instance only**: each process consumes `message_outbox` with its own worker, and `message` / `conv_change` frames are written to the local Hub only. With replicas, a user connected to instance B will not receive messages sent on instance A (Redis covers rate limiting and kicks, not message delivery). Keep one instance in production, or make the front proxy route by conversation/user stickiness; real cross-instance broadcast is phase two.

```
Browser ──HTTPS──▶ nginx (static assets + /api proxy + /ws upgrade)
                        │
                        └──▶ modernchat-server (:8080) ──▶ MySQL 8.0
```

Config samples:

- `deploy/nginx.conf.example` — bare metal (systemd + nginx)
- `deploy/nginx.compose.conf` — Docker Compose

**nginx must configure Upgrade headers for `/ws`**, otherwise the WebSocket handshake fails (see §7). The site needs a history fallback for the website and `^~` prefix blocks for `/content/docs/` and `/docs`: panel-style "sensitive files" regexes (case-insensitive `CHANGELOG.md` / `README.md` / `LICENSE`) otherwise turn `/content/docs/changelog.md`, `/content/docs/*-readme.md` and `/docs/changelog.md` into 404s (see `deploy/nginx.conf.example`).

### 1.0 Single-binary deployment (optional, `embedweb`)

The default build does **not** embed the frontend; static assets stay with nginx. When you want "download one file and run it" (intranet trials, single-board machines, demos), the build tag can pack `web/dist` into the binary:

```bash
cd web && npm ci && npm run build        # produces web/dist (with precompressed .gz/.br)
cp -r web/dist server/internal/webui/site   # this directory is gitignored
cd ../server && go build -tags embedweb -o bin/modernchat-server ./cmd/server
```

- Without `-tags embedweb`, `webui.Assets()` returns `nil`, no fallback route is registered and behaviour is identical to before. With the tag, unmatched paths fall back to `index.html` following SPA rules.
- An unfilled `site/` (only `.gitkeep`) or one without `index.html` never panics: `Assets()` logs one error and returns `nil`, so the service still starts (just without serving the frontend).
- **Caching**: the `assets/` prefix is treated as content-hashed and immutable (`max-age=31536000, immutable`); `index.html` and everything else is `no-cache` so a release takes effect immediately.
- **Unmatched paths under `/api/`, `/ws` and `/uploads/` still return 404** and never fall back to HTML — otherwise the client would parse HTML as JSON and report an error unrelated to the real cause.
- **Compression**: in single-binary mode frontend responses go through the application's gzip middleware (BestSpeed, skipped below 1 KB) instead of nginx's `gzip_static`. For high-traffic public sites, nginx (brotli + CDN + long caching) is still the better choice; single binary suits intranets and low-traffic setups.
- **Not a fit**: scenarios that need per-filename edge cache rules or shipping the frontend to a CDN — embedding ties the frontend to the binary's lifecycle, so any frontend change means re-releasing the binary.


---

## 2. Environment Variables (full table)

The backend reads all config from environment variables (`server/internal/config/config.go`); the `.env` file lives in `server/` (gitignored, **never commit it**).

| Variable | Default | Required | Notes |
|---|---|---|---|
| `PORT` | `8080` | no | backend listen port |
| `GIN_MODE` | `release` | no | keep `release` in production; `debug` allows an auto-generated random `JWT_SECRET` |
| `DB_DSN` | `root:root@tcp(127.0.0.1:3306)/modernchat?...` | **yes** | MySQL DSN, keep `utf8mb4&parseTime=True&loc=Local` |
| `DB_MAX_OPEN_CONNS` | `200` | no | Max open pool connections; in multi-instance deployments the sum across instances must stay within the MySQL `max_connections` budget; invalid values fall back to 200 |
| `DB_MAX_IDLE_CONNS` | `50` | no | Max idle connections; falls back to `MaxOpen/4` if negative or above `DB_MAX_OPEN_CONNS` |
| `DB_CONN_MAX_LIFETIME_MINUTES` | `60` | no | Connection max lifetime in minutes; ≤0 falls back to 60. Watch `modernchat_db_pool_wait_count_total` for saturation |
| `JWT_SECRET` | none | **yes** (prod) | signing key, **≥32 bytes**; production refuses to start unset. Generate: `openssl rand -hex 32`. **Changing it makes stored SMTP / Tencent Cloud SES / Redis / object storage secrets undecryptable** (see §2.1) |
| `MIGRATE` | `false` | no | `true` / `1` / `yes` / `on` runs the embedded versioned SQL at startup. Migrations are compiled into the binary; a missing source, dirty schema or version below the code's expected version fails startup |
| `E2EE_MASTER_KEY` | empty (derived from `JWT_SECRET`) | no (strongly recommended) | E2EE escrow master key, 32 bytes base64/hex; a startup warning is logged when unset. **Replacing it or `JWT_SECRET` directly makes old escrowed keys undecryptable** (history lost); for rotation, put the old value in `E2EE_MASTER_KEY_PREVIOUS` so old seals are lazily re-sealed under the new key |
| `E2EE_MASTER_KEY_PREVIOUS` | empty | no | Previous E2EE master keys (comma/semicolon/whitespace separated, multiple allowed), used only during rotation to open and lazily re-seal historical escrowed keys; remove after all old seals have been re-sealed |
| `FRONTEND_URL` | `http://localhost:5173` | **yes** | allowed frontend origins, comma-separated. Used for the **WS Origin whitelist + CORS whitelist** and the site base of recovery links. List every client origin (e.g. desktop dev `http://localhost:1420`, mobile debug address); omissions cause that client's WS handshake and cross-origin REST to be rejected |
| `SITE_URL` | same as first `FRONTEND_URL` entry | no | Site root URL used for the `{{siteUrl}}` placeholder in local HTML email templates (links and footer of reset-password / verification-code / notice mails; templates no longer hard-code a domain). Falls back to the first `FRONTEND_URL` origin when unset |
| `MIN_CLIENT_VERSION` | empty | no | minimum client version (e.g. `0.2.0`). Clients probe `GET /api/client/version` and prompt upgrades; **empty = no limit**, never blocks older clients |
| `TRUSTED_PROXIES` | `127.0.0.1,::1` | no | trusted reverse-proxy ranges; **setting it explicitly to an empty string = trust no proxy** (XFF is then not used to derive client IPs) |
| `PLUGIN_MAX_SIZE` | `1048576` (1 MB) | no | plugin upload size cap (bytes) |
| `LOG_LEVEL` | `info` | no | `debug` / `info` / `warn` / `error` |
| `LOG_DIR` | `logs` | no | log directory; empty = stdout only |
| `DATA_DIR` | `data` | no | data directory; uploaded images / voice / video live in `DATA_DIR/uploads/YYYY/MM/`. **Ignored when using object storage** (files are not written locally) |
| `LOG_RETAIN_DAYS` | `15` | no | log retention days |
| `REDIS_ADDR` | empty | no | when set: ① REST/WS/plugin rate limiting uses a Redis shared quota (multi-instance); ② bans/single-device sign-outs are broadcast instantly to all instances via Redis Pub/Sub (channel `mc:ws:kick`). Connection failures fall back to in-memory limiting and single-instance kicks (remote instances still converge via the existing 5s per-frame check); a broken subscription retries with exponential backoff (200ms–30s) without a restart. **Editable in the admin console** (restart required) |
| `REDIS_PASSWORD` | empty | no | Redis password. **Editable in the admin console** (restart required, stored encrypted) |
| `REDIS_DB` | `0` | no | Redis DB number. **Editable in the admin console** (restart required) |
| `SMTP_HOST` | empty | no | when empty, recovery links only go to the server log (**users get no email**). **Editable in the admin console** |
| `SMTP_PORT` | `587` | no | `465` = implicit TLS (QQ / 163 recommended); `587` = STARTTLS. **Editable in the admin console** |
| `SMTP_USER` | empty | no | login user; QQ / 163 use an **auth code**, not the account password. **Editable in the admin console** |
| `SMTP_PASS` | empty | no | auth code / password. **Editable in the admin console** (stored encrypted) |
| `SMTP_FROM` | `modernchat@localhost` | no | sender, **QQ / 163 require it to equal `SMTP_USER`**, otherwise mail is rejected. **Editable in the admin console** |
| `MAIL_PROVIDER` | `smtp` | no | mail transport: `smtp` (uses `SMTP_*`), `api` (generic HTTP API), or `ses` (official Tencent Cloud SES SDK). Admin-console settings take precedence |
| `MAIL_API_URL` / `MAIL_API_KEY` | empty | no | required when `MAIL_PROVIDER=api`: generic JSON delivery URL and Bearer token. Works with SendGrid / Resend / Mailgun endpoints; the admin-console key is encrypted at rest and never echoed |
| `MAIL_SES_SECRET_ID` / `MAIL_SES_SECRET_KEY` | empty | no | required when `MAIL_PROVIDER=ses`: Tencent Cloud SecretId / SecretKey. The admin-console key is encrypted at rest and never echoed |
| `MAIL_SES_REGION` | `ap-hongkong` | no | SES region, default Hong Kong; mainland China sites use `ap-guangzhou` / `ap-shanghai`. Templates and sender domains are isolated per region, so a wrong region cannot find them; editable in the admin console |
| `MAIL_SES_TEMPLATE_ID` | empty | no | **verification code template** ID (numeric), variables: `code` / `minutes` / `email` / `username` / `year`. Tencent Cloud requires templates to reflect a concrete business case and keeps a variable:text ratio of 1:5 or less; all-variable templates are rejected. When empty, sends plain text via `Simple` (requires non-template sending permission) |
| `MAIL_SES_RESET_TEMPLATE_ID` | empty | no | **password reset template** ID (numeric), variables: `token` / `minutes` / `email` / `username` / `year`. The site domain is hard-coded in the template body (Tencent Cloud requires deterministic URL domains); when empty, sends plain text via `Simple`. Ready-to-copy HTML: [email-templates.md](email-templates.md) |
| `LOG_RESET_LINK` | `false` | no | legacy config compatibility: when enabled with no mail transport, logs only the **target site** (scheme + host). Tokens and full links are never written to logs. To diagnose mail delivery use the admin console's "Send test email" instead of retrieving a token from logs |
| `WEB_UPDATE` | `true` | no | site admin console "online update" switch. When `false`, all `/api/admin/update/*` endpoints are unavailable and automatic updates are disabled too; Docker / bare metal deployments are unavailable automatically (see §4.2) |
| `AUTO_UPDATE` | `false` | no | default automatic update switch: on systemd-managed deployments, periodically check GitHub Releases on the selected update channel (Stable / Beta prerelease) and upgrade automatically on a new version (same path as the admin console update). **Off by default** — release packages only carry a same-origin `.sha256` with no signature, so a hijacked hosting account defeats the check and unattended upgrades turn that into server RCE. Enable with `true` (as the default) and keep `RELEASE_*` on https; the site owner can also toggle it in the admin console's Online Update tab with their current password (`PUT/DELETE /api/admin/update/auto`; the preference is persisted in `DATA_DIR/logs/update-auto`; the channel preference is persisted in `DATA_DIR/logs/update-channel`; both survive restarts). Only active for systemd-managed deployments; Docker / bare metal skip it. Every trigger writes an `auto_update` audit |
| `AUTO_UPDATE_INTERVAL` | `30` | no | automatic-update check interval in minutes (min 5, max 1440; values below 5 or invalid fall back to 30). GitHub's anonymous API limit is 60/hour/IP — for multiple instances behind one IP configure `GITHUB_TOKEN` or increase the interval |
| `RELEASE_API_URL` / `RELEASE_DL_URL` | empty | no | release update source: GitHub latest formal release API and download prefix, written into `.env` by `install.sh`; when both are empty, addresses are derived from `RELEASE_REPO_GITHUB` (or the default official repo). The Beta channel reads prereleases from the `/releases` list of the same API (falls back to the repo-derived URL when the explicit API is not a `/releases/latest` URL). **Explicit addresses must be https**: non-https values are rejected and replaced by the official derived URLs (the `.sha256` and the package share one channel, so plaintext can tamper with both); loopback http is allowed for local mirrors/tests |
| `RELEASE_REPO_GITHUB` | `modern-day-team/modern-chat-new` | no | repo hosting the releases (`owner/repo`): derives the update source when the explicit URLs are unset; point it at a fork / mirror repo if needed |
| `GITHUB_TOKEN` | empty | no | optional GitHub API token: anonymous `api.github.com` calls are limited to 60/hour/IP, a token raises it to 5000/hour and enables private-repo checks. Sent only with GitHub-host update requests, never logged |
| `SSO_SITE_URL` / `SSO_APP_BASE` / `SSO_HUB_URL` / `SSO_CLIENT_ID` / `SSO_CLIENT_SECRET` | empty / `/app` | no | unified login (aggregated login center): enabled only when all are set; when disabled every `/api/auth/sso/*` answers 404. `SSO_APP_BASE` must match the frontend mount prefix (empty when the SPA sits at the site root). The Provider is `Modernchat-Hub` (not the SSO service): set `SSO_HUB_URL` to Hub's public URL and register `SSO_CLIENT_ID/SECRET` on Hub's dashboard (secret shown once); see the Client Integration Guide |
| `METRICS_TOKEN` | empty | no | when non-empty, `GET /api/metrics` requires `Authorization: Bearer <token>`; when empty, release mode returns 401 and development only allows loopback (anonymous requests from the LAN still get 401) |
| `LEGACY_API_SECRET` | empty | no | legacy migration secret (at least 32 bytes), must match `MC_MIGRATE_SECRET` in the legacy site's `chat/migrate_config.php`. When empty, every `/api/migrate/*` endpoint answers "migration disabled" |
| `LEGACY_DB_DSN` | empty | no | legacy database (**read-only account**) DSN; the migrator only reads and never writes. Production shape: `legacy_ro:<password>@tcp(127.0.0.1:3306)/chat?charset=utf8mb4&parseTime=True&loc=Local` |
| `LEGACY_UPLOAD_BASE` | empty | no | public prefix of the legacy upload directory (e.g. `https://legacy.example.com/chat/`), used to rewrite legacy avatar relative paths into reachable URLs. When empty, relative-path avatars are treated as unset (returned empty); absolute `http(s)://` addresses pass through unchanged |
| `LEGACY_TZ` | empty | no | timezone of legacy database timestamps (IANA name, e.g. `Asia/Shanghai`). Empty uses the server's local timezone; legacy timestamps carry no zone, so set it explicitly when migrating across zones |
| `BACKUP_DIR` | `<DATA_DIR>/backups` | no | database backup output directory |
| `BACKUP_INTERVAL_HOURS` | `0` | no | automatic backup interval in hours; `0` = only the manual "Backup now" in the admin console |
| `BACKUP_RETAIN` | `7` | no | number of automatic backups to retain (oldest deleted beyond this) |
| `MYSQLDUMP_PATH` | `mysqldump` | no | `mysqldump` executable path (absolute path when not on PATH) |
| `VAPID_PUBLIC_KEY` / `VAPID_PRIVATE_KEY` | empty | no | Web Push key pair; enabled only when both are set, otherwise pushes are skipped silently |
| `VAPID_SUBJECT` | `mailto:admin@localhost` | no | Web Push contact email (`mailto:` prefix) |
| `STUN_SERVER` | `stun:stun.l.google.com:19302` | no | STUN server for voice / video calls (multiple STUN servers can be set in admin `site.callStunServers`, which takes precedence) |
| `TURN_SERVER` / `TURN_USER` / `TURN_PASS` | empty | no | Static TURN relay (all three required; needed for symmetric NAT / strict firewalls; admin static TURN takes precedence). Credentials are served only by authenticated `/api/call/config`, **never** on the public `/api/site`; do not commit them |
| `VOICE_GW_URL` / `VOICE_GW_SECRET` | empty | no | Voice credential gateway (issues short-lived TURN credentials; both required; admin `site.callVoiceGwUrl` / `site.callVoiceGwSecret` take precedence). Falls back to static TURN when unavailable; raw errors only go to server logs |
| `SFU_URL` | empty | no | Video SFU URL (e.g. `wss://video.example.com/websocket`; admin `site.callSfuUrl` takes precedence). The SFU must share `JWT_SECRET` as room-token signing key; deployment and ports in [Voice / Video Call Server Setup](语音视频通话服务器配置.md) |
| `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL` | empty / empty / `gpt-4o-mini` | no | OpenAI-compatible AI gateway (enabled only when all three are set; used by `/api/ai/chat` and the Agent runtime; full URL e.g. `https://api.openai.com/v1/chat/completions`). Related `AI_TIMEOUT_SECONDS=60`, `AI_ALLOW_PRIVATE=false` in `.env.example` |
| `AGENTD_ADDR` / `AGENTD_TOKEN` / `AGENTD_TIMEOUT_SECONDS` | empty / empty / `15` | no | Agent WASM sandbox process `agentd` address (e.g. `127.0.0.1:8091`), shared Bearer token and call timeout; without `AGENTD_ADDR` `sandbox_echo` is unavailable. agentd-side `AGENTD_WASM_DIR` / `AGENTD_ALLOWED_TOOLS` / `AGENTD_MAX_MEMORY_MB` / `AGENTD_MAX_CONCURRENCY` are described in §10 |
| `MCP_SERVERS` | empty | no | MCP external tool source JSON (≤64KB): each entry needs `name` / `url` / `allowedHosts`; `risk` defaults to `external` and always goes through approval; first hop and redirects are re-checked against the whitelist; restart required after edits. Format and examples in §11 |

> `FRONTEND_URL` notes: comma-separated, each item **without trailing spaces**; a trailing slash is fine (the backend strips it).
> Example: `FRONTEND_URL=https://chat.example.com,https://intranet.example.com`

### 2.1 Admin-configurable Settings (Database Overrides Environment Variables)

Values the site admin changes under **Admin console → System settings** are written to the `system_settings` table and **take precedence over environment variables**:

| Priority | Source | When it takes effect |
|---|---|---|
| High | Admin console "System settings" | Mail (SMTP / API / SES): **hot-applied on save**; Redis: restart required; **site / chat rules / upload limits / login security: immediate (no restart)** |
| Low | Environment variables | read at startup |

So environment variables still act as a fallback (containerized deployments can run without touching the database), but **once configured in the admin console, the database wins**. The startup log prints `smtp config loaded from database` when the database config is used.

**Operational parameters at a glance** (take effect immediately after saving in the admin console, no restart):

| Group | Setting | Range / default | Where it applies |
|---|---|---|---|
| Site | Site name | ≤40 chars, default `ModernChat` | browser title, login page |
| Site | Open registration | on / off (default on) | register endpoint 403, login page hides the entry |
| Site | Maintenance mode + notice text | default off | non-admins get 503 + maintenance page (see below) |
| Site | Voice & video calls | on / off (default on) | when off: frontend hides both entries, `GET /api/call/config` returns 403, and `call.*` WS signaling is rejected (effective immediately, no restart) |
| Site | Voice / video call settings | separate group: STUN list, static TURN (URL / user / password), voice gateway (URL / shared secret), force relay, SFU URL (`callSfuUrl`), voice monthly quota (default 300, 0 = unlimited), video monthly quota (default 60, 0 = unlimited) | admin save takes effect immediately and overrides env; secrets are write-only and encrypted; `callSfuUrl` must be `ws://` / `wss://` |
| Site | Media domain allowlist (`mediaDomains`) | newline / comma separated, `*.example.com` supported; empty = trust no external domain | delivered by `/api/site`; clients allow external image / video / audio URLs accordingly |
| Site | E2EE global switch (`e2ee.enabled`) | default on | when off every conversation uses plaintext; `/api/site` `e2eeEnabled` syncs |
| Site | Registration requires invite code | default off | registration must carry a valid invite code |
| Site | Registration requires email verification | default on (needs a mail transport) | register page shows email (required) + verification code; same email has a 60-second cooldown, is valid for 10 minutes, and is invalidated after 5 consecutive wrong attempts. **Without a mail transport there is no silent fallback any more**: registration fails with 503 except for the first account, and enabling this switch without a mail transport returns 400. The first account is exempt from the code but **must still provide an email** (it is saved so the password can be recovered later). A user's "change email" also goes through a verification code (sent to the new address); without a mail transport, that action is rejected |
| Chat | Single message length | 100–5000, default 1000 | WS validation + input counter |
| Chat | Recall window | 0–60 minutes, default 2; **0 = recall disabled** | WS validation + context menu |
| Chat | Group member limit | 2–2000, default 200 | join transaction validation |
| Upload | Image / voice / group file / video size | 1–32 / 1–32 / 1–200 / **1–100** MB, default 8 / 5 / 20 / **30** | upload endpoints (the request-body middleware is loosened with a 200 MB ceiling) |
| Security | Login failure threshold | 0 (off) or 2–20, default 5 | login endpoint 429 |
| Security | Lockout duration | 1–1440 minutes, default 15 | same as above |

**Security design**:

- **Secret fields are encrypted at rest** (`smtp.pass` / `mail.apiKey` / `mail.sesSecretKey` / `redis.pass` / `storage.secretKey` / `site.callVoiceGwSecret` / `site.callTurnPass`) with AES-256-GCM; the key is derived from `JWT_SECRET`.
- The API **never echoes secrets in plaintext**; it only returns `hasPass` / `hasApiKey` / `hasSesSecretKey` / `hasCallVoiceGwSecret` / `hasCallTurnPass` booleans; leaving the field empty on submit means "do not modify". `mail.sesSecretId` is a public identifier and is echoed normally.
- Every save and test send is written to the audit log (`admin_audits`).
- Out-of-range numbers **return 400 directly** (no silent clamping); missing / dirty values fall back to defaults on read, so one bad value never wedges a feature.

> ⚠️ **Side effects of changing `JWT_SECRET`**: the encryption key is derived from it, so after a change **already-saved secrets can no longer be decrypted** — those settings become unreadable, SMTP / SES stops working, and the Redis password is lost.
> Fix: after changing `JWT_SECRET`, re-enter the SMTP password / API Key / SES SecretKey / Redis password / object storage SecretKey in the admin console.
> If you only want everyone to log in again, use "reset password" or bump `token_version` — there is **no need** to change `JWT_SECRET`.

> **Reverse proxy (2026-12 hardening)**: `TRUSTED_PROXIES` must cover the nginx address/CIDR; every nginx location (including `/ws`) must overwrite `X-Forwarded-For` instead of forwarding the client value. The compose default subnet is `172.28.0.0/16`. The example vhosts deny `/server/`, `/data/`, `/.git/` and `.env` under the install root.

### 2.2 Object Storage (Where Images / Voice Live)

Chat images and voice **store only a URL**; where the file lands is decided by config:

| Case | Storage location | URL shape |
|---|---|---|
| Endpoint + Bucket not set in the admin console | local disk `DATA_DIR/uploads/YYYY/MM/` | `/uploads/2026/11/xxx.png` (served statically by the backend) |
| Endpoint + Bucket set in the admin console | S3-compatible storage (AWS S3 / MinIO / Alibaba Cloud OSS / Tencent Cloud COS) | `<publicBase>/2026/11/xxx.png` or the auto-assembled endpoint/bucket |

Key points:

- **`storage.publicBase`**: the public access prefix (CDN domain); when empty it is auto-assembled from `endpoint/bucket`.
- **Incomplete object storage config (bucket set but endpoint / AccessKey / SecretKey missing) falls back to local storage** so uploads stay available; a complete config with init/upload failures still returns a hard error and never falls back to local, avoiding data split.
- **Switching storage does not migrate historical files**: `/uploads/...` in old messages is still served locally (as long as the `uploads/` directory still exists), and new messages use the new storage. Full migration requires moving files yourself with `mc`/`rclone` and batch-updating `messages.content`.
- **`/uploads` requires login**: supports `Authorization: Bearer` or a same-origin `mc_auth` cookie (`UploadAuth`); directory listing always 404; responses use `Cache-Control: private, max-age=3600` + `nosniff` — no longer `public/immutable`, so private attachments never enter shared proxy caches.
- **Cross-site deployment warning**: `mc_auth` is `SameSite=Lax`, so when the frontend and API are on different sites, `<img src=".../uploads/...">` sends no cookie and gets 401. Prefer a same-domain reverse proxy; for true cross-site, expose S3/CDN public domains instead, or fetch blobs with `Authorization` from the frontend.
- **S3 mode boundaries**: new files are absolute `publicBase` URLs and bypass `/uploads` auth — access control is the bucket policy / CDN's job; historical `/uploads/` is still served locally. See [Security & Migration Guide.md](安全与迁移指南.md) §1.
- **Type is decided by file header**: renaming HTML to `.png` is rejected (blocks stored XSS); audio accepts browser-recording containers `video/webm` / `application/ogg` / `video/mp4`. Per-type size limits are adjustable under "System settings → Upload limits"; emoji stickers are fixed at 2 MB.
- **One file per image**: the browser already compresses to max edge 1600 / webp before upload, and the server **no longer** derives a `_t.jpg` thumbnail — the bubble, lightbox, save and download all use the same main image. Legacy `_t.jpg` files are no longer referenced by any message, so "clean orphan attachments" reclaims them as ordinary orphans (still subject to the 24-hour protection window).
- **Total quota and orphan cleanup**: `upload.maxStorageMB` (0 = unlimited) caps the local upload directory total; the admin console "Storage" tab shows usage and cleans up orphan files. GC collects references by `/uploads/` prefix from message bodies, emoji reactions, group files, group avatars and user avatars — **it does not enumerate by message type**; legacy derived thumbnails are **not** marked as referenced and are reclaimed as orphans; files newer than 24 hours are kept; it scans only local `DATA_DIR/uploads`, so S3 orphan objects are out of scope.

### 2.3 Maintenance Mode (Standard Procedure for Upgrades / Incidents)

Entry: Admin console → System settings → Site info → Maintenance mode.

Once enabled:

| Target | Behavior |
|---|---|
| Regular user (logged in) | page switches to the maintenance page within 30 seconds; business endpoints return **503** + custom text |
| Anonymous visitor | sees the maintenance page directly; registration / password recovery are also blocked |
| Admin | **unaffected**: can log in, access the admin console and all endpoints normally |
| WebSocket | non-admin handshakes are rejected outright; existing connections can no longer send or receive |

Paths kept available (deliberate by design — do not change):

- `/api/auth/login` — **the only entry for admin login**, must remain
- `/api/site` — the frontend maintenance page relies on it for the site name and text
- `/api/health`, `/api/version` — health probes
- `/api/livez`, `/api/readyz` — liveness / readiness probes (readiness still works in maintenance mode: shedding traffic and maintenance are two different things)

**Standard flow**:

1. Enable maintenance mode in the admin console and fill in the estimated recovery time (visible to users);
2. Perform the upgrade / fix;
3. Disable maintenance mode; users recover automatically within 30 seconds.

**Troubleshooting**:

- **Users report 503**: first check `maintenanceMode` from `GET /api/site` — most likely maintenance mode was left on.
- **The admin is locked out too**: the login endpoint always works under maintenance, so sign in from the login page with an admin account; if even login fails, that is a different problem (check backend logs and DB connectivity), unrelated to maintenance mode.
- **Raised the upload limit but uploads still fail**: check whether nginx sits in front — when `client_max_body_size` is below the application limit, nginx returns 413 first (when the app message and nginx behavior disagree, suspect this layer first).

---

## 3. First Deployment

### 3.1 One-command Install Script (recommended, BT Panel style)

> **Logs**: the whole run is mirrored to `/var/log/modernchat/install-<timestamp>.log` (`install-latest.log` is a symlink to the latest); `scripts/update.sh` logs go to `logs/update-*.log` in the repo.
>
> **Resume after failure**: re-run the same command after a failed install; completed stages are skipped automatically and parameters are not asked again (progress and parameters live in `/var/lib/modernchat/install-state`, permissions 600). Every "skipping completed stage" notice includes how to re-run: **only that stage** — `sed -i '/^STAGE_<name>=done$/d' /var/lib/modernchat/install-state` then re-run; **everything** — `FORCE=1 bash install.sh` or `bash install.sh --force`. Creating the database and user are idempotent, so an interrupted run continues where it stopped.
>
> **Panel path adaptation**: nginx binary and vhost directory are auto-detected — standard install (`/etc/nginx/conf.d`), BT Panel (`/www/server/panel/vhost/nginx`, binary `/www/server/nginx/sbin/nginx`), 1Panel / OpenResty; when none is detected you may enter the directory included by `nginx.conf` manually. Reload uses the detected binary (panel-built nginx does not go through systemd). Note: the panel's "Websites" list does not show sites written by the script (this affects neither running nor access).

On a **fresh Linux server** (Ubuntu / Debian / CentOS family, root):

```bash
curl -fsSL https://github.com/modern-day-team/modern-chat-new/raw/main/scripts/install.sh -o install.sh
bash install.sh
```

The script does the whole flow "BT Panel style" and only asks a few questions:

1. **Environment self-check and gap filling**: installs whatever is missing — curl/tar basics, MySQL 8, nginx. **No Go / Node / git needed** (no local compilation anymore).
2. **Download the release**: fetch the prebuilt package `modernchat-<version>-linux-<arch>.tar.gz` from GitHub Releases (sha256 verified; contains the backend binary + frontend dist + migration SQL + deploy scripts). `RELEASE_TAG=v0.10.3` pins the version (default latest).
3. **Automatic database creation**: MySQL is installed automatically when absent locally; for an existing instance (BT Panel / cloud database) choose "external" and fill in the connection info. Creates the `modernchat` database + a dedicated account, creating both `'localhost'` and `'%'` hosts to work around BT Panel restrictions. The **application DB password** can be preset with the `DB_PASS` environment variable or entered interactively; pressing Enter generates a random password — the final summary **explicitly prints** the database account and password (also stored in `server/.env` and `/var/lib/modernchat/install-state`, both 600; install logs are 600 too, root-readable only). In automatic-install mode MySQL root is **passwordless (auth_socket)**; the summary gives the command to set a root password (setting one does not affect the app, which uses the dedicated account).
4. **Configuration and persistence**: generates `JWT_SECRET`, writes `server/.env` (including `RELEASE_API_URL` / `RELEASE_DL_URL` for online updates), registers the systemd service `modernchat@<port>`, generates and loads the nginx config (static hosting + `/api` proxy + `/ws` upgrade + `/ws` access log off).
5. **Print the site link**: with a domain → `http://domain` (with the port when not 80); without one → `http://public-IP:port`. The first registered account automatically becomes the site admin.

Environment variables support non-interactive runs (unset items are still asked):

```bash
INSTALL_DIR=/opt/modernchat DOMAIN=chat.example.com SITE_PORT=80 BACKEND_PORT=8080 \
DB_MODE=external DB_HOST=127.0.0.1 DB_PORT=3306 DB_ROOT_USER=root DB_ROOT_PASS=xxx \
RELEASE_TAG=latest bash install.sh
```

**Pre-releases** (published automatically on every PR merge): after a PR merges into `main`, `.github/workflows/prerelease.yml` packages and publishes a GitHub Pre-release with tag `v<latest formal CHANGELOG version>-pre.<NNN>` (`pre.` plus a three-digit pre-release number starting at 000 and incrementing for that stable version, e.g. `v0.16.0261226-pre.000`) and the same assets as a formal release (`modernchat-<tag>-linux-{amd64,arm64}.tar.gz` + `.sha256`). Pre-releases are marked `prerelease`; GitHub `/releases/latest` only returns the latest formal release, so the installer's default `latest`, the console's online update and auto-updates never pick them. See [Pre-releases](docs/ops/预发行版.md) for triggers, number allocation, idempotency, permissions and troubleshooting. Use an explicit tag only in test environments:

```bash
RELEASE_TAG=v0.16.0261226-pre.000 bash install.sh   # install a specific pre-release
./scripts/update.sh v0.16.0261226-pre.000           # update a release deployment to a specific pre-release
```

**Formal release flow** (publishing a new version for install / update):

1. Update `CHANGELOG.md` to finalize the version, align the `package.json` / `package-lock.json` of `web/` and `website/` plus the official site hero badge to the same version; run `sh scripts/check-version.sh` and make it pass (the baseline is the latest stable version in CHANGELOG);
2. Tag (e.g. `v0.10.3`) and push — **pushing the tag triggers GitHub Actions to do the next two steps automatically** (`.github/workflows/release.yml`: verify version consistency → run `scripts/package-release.sh` to package dual-arch assets → publish the GitHub Release and upload assets);
3. Manual publishing (without Actions, or when re-packaging): run `scripts/package-release.sh` on a build machine (needs Go + Node) — it produces `dist-release/modernchat-<version>-linux-{amd64,arm64}.tar.gz` and the matching `.sha256`, then upload them as GitHub Release assets (the install script and the console's online update download from here automatically).

Day-to-day commits are gated by CI (`.github/workflows/ci.yml`, triggered on pushes to main / PRs): version consistency, backend gofmt / vet / test (integration tests auto-skip without MySQL), frontend vue-tsc / oxlint / eslint (check-only, no rewriting) / token audit / build, and website type-check & build; stale runs are cancelled automatically on rapid successive pushes. On PRs, app groups (backend / web / website / Rust / E2E / nginx) trigger conditionally on the changed paths (filter job, see §9): a docs / changelog / root-script-only PR only waits on “version consistency”, Gatekeeper and Merge Authorization before it can merge.

Notes:

- **HTTP/2 and HTTP/3**: the installer generates a plain-HTTP site (TLS is yours to configure), with no h2 / h3. After enabling HTTPS, add `http2 on` and the QUIC listener per §3.4, and open **UDP 443** as well.
- **Cloud security groups**: the script opens ufw / firewalld, but cloud console security groups must be opened manually for the site port (BT Panel users: Security → port rules).
- **BT Panel users**: you can also skip nginx install in the script — install MySQL 8.0 and nginx from the app store first, then run the script and choose the "external" database; the generated nginx config (`/etc/nginx/conf.d/modernchat.conf`) can be copied into the BT Panel site config.
- **Debian 12 caveat**: the apt repo only has MariaDB (no MySQL 8 ngram full-text index, so message-search migration 0022 is unusable); prefer "external" with a MySQL 8 installed by BT Panel.
- SMTP password recovery / Web Push / object storage / Redis are all optional and can be configured later under "Admin console → System settings".

### 3.2 Full Uninstall

```bash
bash /opt/modernchat/scripts/uninstall.sh            # interactive confirmation
bash /opt/modernchat/scripts/uninstall.sh /opt/modernchat   # explicit install directory
AUTO_CONFIRM=yes PURGE_DB=yes DELETE_FILES=yes bash scripts/uninstall.sh   # non-interactive full removal
```

What is removed and default behavior:

| Item | Behavior | Default |
|---|---|---|
| Backend service | stops and removes the `modernchat@<port>` template unit (including hot-updated old and new instances) and legacy units | always removed |
| nginx config | removes only config files **carrying the generated marker** (never hand-written config), then reloads | always removed |
| Database | `DROP DATABASE` + drop the dedicated user (both `'localhost'` and `'%'`) | **kept by default**, requires confirmation |
| Install directory | includes code, `server/.env`, uploaded files, logs | **kept by default**, requires confirmation |
| Install/update logs | removed with the install directory; `/var/log/modernchat/` is kept | kept |

System-level components such as Go / Node / MySQL / nginx are not uninstalled (other apps may use them).

### 3.3 Manual Deployment

```bash
# 1. Pull the code
git clone https://github.com/modern-day-team/modern-chat-new.git && cd modern-chat-new

# 2. Prepare the database
mysql -uroot -p -e "CREATE DATABASE modernchat CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"

# 3. Configure
cp server/.env.example server/.env
# Edit server/.env: at least DB_DSN / JWT_SECRET / FRONTEND_URL

# 4. Build & start
cd server && go build -o ../bin/modernchat-server ./cmd/server   # add .exe on Windows
../bin/modernchat-server

# 5. Build the frontend and hand it to nginx
cd ../web && npm ci && npm run build     # output in web/dist, plus .gz / .br precompressed files

# 6. Verify
curl http://127.0.0.1:8080/api/health     # {"status":"ok"}
curl http://127.0.0.1:8080/api/version
```

**The first registered account automatically becomes the site admin** (`role=admin`); everyone after is a regular user. Registration entry: "Register now" on the login page.

### Static Asset Compression (must-read for deployment)

`npm run build` produces `dist/` and also generates a `.gz` and `.br` alongside every text asset (handled by `scripts/precompress.mjs`, Node built-in zlib, no extra dependencies).

Two matching nginx settings (`deploy/nginx.*.conf` already includes them):

```nginx
gzip_static on;   # serve .gz directly when present, zero runtime CPU
gzip on;          # real-time compression fallback when no precompressed file
```

Measured results (all assets):

| Form | Size | Ratio |
|---|---|---|
| Raw | 1288 KB | 100% |
| gzip | 358 KB | 28% |
| brotli | 311 KB | 24% |

Actual first-screen transfer drops from **161 KB to about 65 KB**.

> **brotli needs an extra module**: stock nginx does not ship `ngx_brotli`; run `nginx -V 2>&1 | grep -i brotli` before enabling, otherwise the config makes nginx fail to start. The relevant lines in the config file are commented out by default. Even if not enabled, keeping the `.br` files is harmless (no bandwidth used; they are only read when the module is installed).

> Recompress only (without rebuilding): `cd web && npm run compress`.

### 3.4 HTTP/2 and HTTP/3 (QUIC)

TLS terminates at nginx. `deploy/nginx.conf.example` and `deploy/nginx.compose.conf` enable **HTTP/2** on TCP 443 by default and also listen on **UDP 443 for HTTP/3**:

```nginx
listen 443 ssl;
http2 on;
listen 443 quic reuseport;                  # HTTP/3 (QUIC)
http3 on;
add_header Alt-Svc 'h3=":443"; ma=86400' always;
```

**Prerequisites**

| Requirement | Notes |
|---|---|
| nginx version | HTTP/3 needs ≥ 1.25.0 (`http2 on` syntax needs ≥ 1.25.1); official 1.26+ packages compile `http_v3_module` — check with `nginx -V 2>&1 \| grep -o with-http_v3_module`. Without the module, delete the three QUIC lines and you are back on HTTP/2 |
| TLS | HTTPS + TLS 1.3 is required (`ssl_protocols` already includes it); HTTP/3 never runs on plaintext |
| Ports | Open **UDP 443**: `ufw allow 443/udp` or `firewall-cmd --permanent --add-port=443/udp && firewall-cmd --reload`, plus the cloud security group. With TCP only, HTTP/2 still works and the browser silently stays on it |
| CDN / LB | An upstream CDN may rewrite or strip `Alt-Svc`; HTTP/3 has to be enabled on the CDN as well. This config covers only the direct nginx link |
| Public port | `:443` in `Alt-Svc` is the public port; adjust it when Docker maps e.g. 8443:443 |

**The Alt-Svc / add_header pitfall**: nginx `add_header` does not inherit across levels — once a location declares any `add_header`, every server-level header is dropped. `/app/`, `/app/assets/` and `/app/sw.js` already declare their own headers, so each repeats `Alt-Svc`; add it to any new location that declares `add_header`, otherwise that path never advertises h3.

**Verification**

```bash
curl -sI --http2 https://your-domain/ | head -n 3         # HTTP/2 200
curl -sI --http3 https://your-domain/ | head -n 3         # requires curl ≥ 7.88 with HTTP/3
curl -sI --http2 https://your-domain/ | grep -i alt-svc   # h3=":443"; ma=86400
```

Browser: open the Protocol column in DevTools → Network; static assets should show `h2` / `h3` after a reload.

**Boundaries**

- Applies only to **browser ↔ nginx**: the upstream to the Go process stays plaintext HTTP/1.1, so the Go side needs no changes.
- **WebSocket does not run over h2/h3**: `/ws` pins `proxy_http_version 1.1` and browsers upgrade over HTTP/1.1; enabling HTTP/3 does not affect chat long connections.
- Uploads still use streaming multipart (`/api/upload`); HTTP/2 multiplexing does not change the per-kind size limits.
- `ssl_early_data` (0-RTT) is **off** by default: 0-RTT requests are replayable, which is a worse trade for POST / upload endpoints.
---

## 4. Upgrading Versions

```bash
# Linux / macOS
./scripts/update.sh            # default hot update (zero downtime)
./scripts/update.sh --cold     # force the legacy restart
./scripts/update.sh --no-restart  # only build and atomically replace artifacts, switch manually later
```

### 4.1 Hot Update (zero downtime, the default for install.sh deployments)

The principle is **blue-green with two instances**:

1. After pulling the code, build the new binary to a temp file and `mv` it into place atomically (the running old process keeps the old inode, so service is unaffected during the build; a direct `go build -o` over a running binary fails with `ETXTBSY`). The frontend builds to `dist.new` and then atomically swaps `dist` (nginx opens files by path, so there is no cache issue).
2. The new instance starts on the **standby port** (`8080`↔`8081` pair, carried by the `modernchat@<port>.service` template unit, both instances coexisting); proceed only after the health check passes.
3. Change the `upstream modernchat_backend` port in the nginx config → `nginx -t` → `nginx -s reload` (reload is zero-downtime for established connections; new requests go to the new instance).
4. `systemctl stop` the old instance: SIGTERM triggers the backend's **graceful shutdown** (in-flight HTTP requests finish in ≤10s, WS disconnects); online clients reconnect to the new instance automatically and backfill messages from the disconnection period incrementally by `clientMsgId`, so no message is lost.
5. Any failing step rolls back automatically: the new instance is stopped, the upstream is rolled back, and the old instance keeps serving.

State is recorded in `.hotupdate` at the repo root (`BASE_PORT` / `ACTIVE_PORT`), created by install.sh and maintained by update.sh.

### 4.2 Graphical Update (Site admin console → Online update)

The site admin console adds an "Online update" tab: choose an update channel → check for updates → one-click update, with real-time logs shown in the tab throughout and status polled every 5 seconds while running. Updates always download a prebuilt release from GitHub Releases:

| Channel | Source | Behavior |
|---|---|---|
| **Stable** (`stable`, default) | GitHub `/releases/latest` | latest formal Release (no prereleases) → download the prebuilt package → sha256 verify → atomically replace artifacts → restart. **No Go / Node / git on the server** |
| **Beta** (`beta`) | GitHub `/releases` list | latest version among prereleases and the latest formal Release; on the same base version a prerelease (`vX.Y.Z-pre.NNN`) counts as newer than the formal release |

Equivalent to the `scripts/update.sh` inside the release package (download a new Release, verify, replace, restart). Boundaries:

| Deployment | Available |
|---|---|
| install.sh (systemd template unit) | yes |
| Docker Compose | no (no toolchain or systemd inside the container; the UI says so) |
| Bare metal nohup | no (restart depends on systemd) |

Security boundaries: only the site admin (`middleware.Admin`) can trigger it; commands and URLs are all fixed — the version comes from the Release server / `origin/main` and never accepts user input; every trigger is written to the operation audit (`admin_audits`, action=`web_update`); the `WEB_UPDATE=false` environment variable disables the endpoints entirely. The endpoints are still essentially "the site admin account can trigger code updates" — a leaked account equals a controllable server: protect admin credentials, or set `WEB_UPDATE=false` when you do not trust multiple admins.

**Automatic updates**: **off by default** on release + systemd deployments (`AUTO_UPDATE=false`). Enable with `AUTO_UPDATE=true` (default) or from the admin console's Online Update tab after re-entering the current login password; after startup the server checks GitHub Releases every `AUTO_UPDATE_INTERVAL` minutes (default 30, minimum 5), and on a new tag runs the same path as the admin console update (download → sha256 verification → extraction path checks → atomic swap → graceful restart). Each automatic trigger writes an `auto_update` audit (`admin_id=0`, `ip=system`). Off by default because packages only carry a same-origin `.sha256` with no signature: a hijacked hosting account or plaintext `RELEASE_*` mirror defeats the check, and unattended upgrades amplify that into server RCE. The admin console's Online Update tab shows the enabled state, last / next check times and most recent result, and allows toggling (`PUT/DELETE /api/admin/update/auto`; enabling requires the current password, disabling does not; the preference is persisted in `DATA_DIR/logs/update-auto` and survives restarts):

| Scenario | Behavior |
|---|---|
| systemd-managed deployment | off by default; active after `AUTO_UPDATE=true` or enabling it in the console, following the selected update channel |
| Bare-metal deployment (no systemd unit) | automatic updates unavailable (restart depends on systemd); the console shows skipReason |
| Docker / bare metal | unavailable (restart depends on systemd); the console shows skipReason |
| `WEB_UPDATE=false` | both graphical and automatic updates off (updater is not initialized), even if `AUTO_UPDATE=true` |

The default comes from `AUTO_UPDATE`; a persisted console choice overrides it, and enabling still requires re-entering the current password. The first check waits a full interval after startup so health checks can settle; a failed check does not block the next round, and a manual update in progress (`busy`) is skipped without queueing. GitHub's anonymous API limit is 60/hour/IP — for multiple instances behind one IP configure `GITHUB_TOKEN` or set the interval to ≥30 minutes.

- **Legacy single-port deployments migrate automatically**: when an old `modernchat.service` (install.sh v1) is detected it is rewritten to the template unit and `.hotupdate` is written, so this upgrade goes through hot update.
- `--cold` forces the legacy `systemctl restart` (a few seconds of downtime; all WS connections reconnect).
- **Docker Compose deployments do not support hot updates yet**: `docker compose up -d --build` rebuilds the container with seconds of downtime (the frontend's reconnection mechanism covers it; no messages are lost).
- **Docker Compose backend health check**: `docker-compose.yml` configures an `/api/health` health check for the backend (busybox wget, 10s interval, 6 retries, 15s start grace), so `docker compose ps` shows backend readiness and compose restarts unhealthy containers.
- **Versions in Docker builds**: `docker compose` passes the `VERSION` / `COMMIT` / `BUILD_TIME` environment variables as build args to `server/Dockerfile` (falling back to `dev` / `unknown` when unset); verify with `curl http://127.0.0.1:8080/api/version` inside the container.
- **Docker build image sources are configurable**: the four build args `GO_IMAGE` / `RUNTIME_IMAGE` / `GOPROXY` / `APK_MIRROR` all default to official sources, so behavior is unchanged without arguments; see the Docker chapter of the README for China-network examples (verify third-party sources yourself).
- **Prebuilt Docker images (GHCR)**: formal tags and pre-release tags are built by `.github/workflows/docker-publish.yml` (called by `release.yml` / `prerelease.yml`) as `linux/amd64` + `linux/arm64` backend images pushed to `ghcr.io/modern-day-team/modern-chat-new`; tag rules: formal releases `vX.Y.Z` / `X.Y.Z` / `X.Y` / `latest`, pre-releases `vX.Y.Z-pre.NNN` / `edge`, all with `sha-<short>`. Backend only (no MySQL or frontend static files), non-root inside the container, listening on 8080; after the first publish make sure the package visibility is Public on the Packages page (the workflow tries to set it automatically and only warns if the token lacks permission).
- **Attachment persistence in containers**: `docker-compose.yml` does **not** mount a volume for `DATA_DIR` (default `data`) by default, so locally uploaded attachments are lost after `docker compose up -d --build` rebuilds the container. Production must mount a persistent volume or switch to S3; the `/uploads` static service itself works fine inside the container.
- `--no-restart`: only builds and atomically replaces artifacts. The running old process keeps the old version; the switch completes on the next `update.sh` run (without arguments).

The script: pulls the remote repo → builds the backend (version injected) → builds the frontend → switches/restarts the service. Manual equivalent:

```bash
cd server
go build -ldflags "-X github.com/modern-day-team/modern-chat-new/server/internal/version.Version=v1.0.0 \
  -X github.com/modern-day-team/modern-chat-new/server/internal/version.Commit=$(git rev-parse --short HEAD) \
  -X github.com/modern-day-team/modern-chat-new/server/internal/version.BuildTime=$(date -u +%FT%TZ)" \
  -o ../bin/modernchat-server ./cmd/server
```

The version is visible in the settings page "About" and `/api/version` (`scripts/update.sh` takes the version with `git describe --tags`, so releasing means tagging).

> **0.10.0 upgrade must-read (historical)**: ① run migration `0021_message_sender_index` (off-peak); ② nginx `client_max_body_size` ≥ **32 MB** (video default 30 MB); ③ "registration requires email verification" is on by default, with the first account exempt. Note: the "automatic fallback" when SMTP is unset was removed in later versions — it now returns 503 for everyone except the first account; see [Security & Migration Guide.md](安全与迁移指南.md) and the CHANGELOG "Unreleased".

---

## 5. Backup & Recovery

Two things must be backed up: the database + the upload directory.

```bash
# 1) Database (users, messages, plugin code, system settings, etc.)
mysqldump -uroot -p --single-transaction --default-character-set=utf8mb4 modernchat > backup_$(date +%F).sql

# 2) Uploaded images / voice / video (only needed with local storage)
tar czf uploads_$(date +%F).tar.gz -C server/data uploads

# Restore
mysql -uroot -p modernchat < backup_2026-10-25.sql
tar xzf uploads_2026-10-25.tar.gz -C server/data
```

- Recommended daily, retain 7–30 days; you can also click "Backup now" in the admin console "Backup" tab, or set `BACKUP_INTERVAL_HOURS` / `BACKUP_RETAIN` to let the service back up automatically (depends on `mysqldump`; use `MYSQLDUMP_PATH` when it is not on PATH)
- **Messages store only URLs** (`/uploads/2026/11/xxx.png`). Backing up only the database without `uploads/` means every image and voice 404s after a restore — the records are there, but the content cannot be opened
- **With object storage you do not need to back up `uploads/`** — the cloud provider handles it; the database backup is still mandatory
- Avatars are saved through the current Storage (local `uploads/` or object storage), with only URLs in `users.avatar` / `avatar_thumb`; pre-upgrade data URLs still display and convert on the user's next change. Backup follows the same rule as message attachments: back up `uploads/` for local deployments, rely on the provider for object storage
- Back up before upgrading (the script never touches data, but migration SQL alters schemas)
- **Migrations that add indexes must run off-peak**: e.g. `0021_message_sender_index` (indexes `messages.sender_id`). MySQL 8 Online DDL does not lock the table by default, but building an index on a large table still uses IO; with a very large message table, run it at low traffic and watch `SHOW PROCESSLIST`

### 5.1 One-time Notes on Migrations 0023 / 0024 / 0025 / 0031 / 0032

| Migration | Content | Impact | Rollback risk |
|---|---|---|---|
| `0023_message_content_text` | `messages.content` widened from `VARCHAR(1000)` to `TEXT` | supports up to 5000-character messages from the admin console; `ALTER` on a big table may take time | rolling back to `VARCHAR(1000)` truncates / fails; check `CHAR_LENGTH(content) > 1000` before rolling back |
| `0024_conversation_direct_key` | `conversations.direct_key` + unique index; `EnsureSingle` made transactional | concurrent direct-chat creation no longer produces duplicate conversations; existing direct chats stay `NULL` | drop the index then the column; the concurrent-duplicate problem returns |
| `0025_friend_email_unique` | unique indexes on `friends` / `email_codes`, including duplicate-friend cleanup | cleanup order is "accepted > pending > rejected, earliest id kept per status"; deleted rows are unrecoverable | you can only drop the index; dirty data does not come back — **backup is mandatory** |

| `0031_friend_friend_index` | composite index `friends (friend_id, status)` | index only, no data changes; safe off-peak (Online DDL in MySQL 8 does not lock the table) | drop the index; friend reverse lookups fall back to a full scan (performance regression only, no data risk) |
| `0032_user_avatar_thumb` | nullable `users.avatar_thumb` TEXT column | adds a column only, no data changes; legacy users have an empty thumb and the frontend falls back to the full image | drop the column; thumbs are not restored, regenerated on the user's next avatar change |

> Numbering note: the repo contains migrations 0001–0052 (including 0026 `legacy_migration` and 0027 `twofa`; there are no 0028–0030 files). The historical "0029 legacy-migration tables / 0030 group-management columns" references are records written by the legacy-site upgrade script into `schema_migrations`, not repository files, so no placeholder migrations are added. `golang-migrate` executes by version number and does not require consecutive versions; new databases follow the existing files in `server/migrations/`.
>
> Since 2026-12-05 the SQL is embedded into the binary with `go:embed`, so no external `migrations/` directory or specific working directory is required. Startup fails loudly if the schema is dirty or behind the expected version (currently `ExpectedVersion=52`) instead of appearing to succeed on an old schema.

Execution order: stop writes / off-peak → backup (full database recommended for 0025) → 0023 → 0024 → 0025 → 0031 → 0032 → start the new version (`MIGRATE=true` runs them in order automatically).
Run manually with `golang-migrate`; versions are recorded in `schema_migrations`; rollback order is reversed (0032 → 0031 → 0025 → 0024 → 0023).
Full rationale and verification items: [Security & Migration Guide.md](安全与迁移指南.md) §6.

### 5.2 Migrations 0033–0052 Overview

| Migration | Content | Impact |
|---|---|---|
| `0033_user_sessions` | login session table (JWT `sid`) | new table, low-risk off-peak |
| `0034_password_reset_token_hash` | password-reset tokens stored hashed | legacy plaintext tokens expire; users re-request reset |
| `0035_plugin_extensions` / `0036_server_plugin_wasm` / `0037_plugin_distribution` | plugin extension columns, server plugin table, distribution deps/engines | additive and backward-compatible |
| `0038_user_last_login` / `0039_ownership_transfers` / `0040_user_sso_sub` | last login time / ownership transfers / SSO `sub` binding | additive columns and new tables |
| `0041_message_outbox` | reliable message delivery queue | new table; the worker consumes automatically on startup |
| `0042_e2ee` | `e2ee_*` tables + `conversations.e2ee_enabled` | additive, opt-in; **must use the migrations to match explicit model table/column names** |
| `0043_agent_runtime`–`0045_agent_approvals` | agents, bindings, run events, audit chain, approvals and `messages.sender_kind/sender_agent_*` | new tables and nullable columns; existing messages default to `sender_kind='user'` |
| `0046_agent_workflows` | cross-conversation scheduled Agent workflows | new table; scheduler claims due rows every 30s |
| `0047_e2ee_escrow` | conversation-key escrow table; `conversations.e2ee_enabled` defaults to 1 and existing rows are backfilled | existing conversations switch to E2EE; the escrow lets the server decrypt, so confirm no escrowed conversations before rolling back |
| `0048_password_hash_length` | widens `users.password_hash` to `VARCHAR(255)` | width-only change, no data touched; rolling back to `VARCHAR(60)` makes upgraded hashes fail on the next write under strict mode |
| `0049_e2ee_key_versions` | adds `e2ee_conv_secrets.key_id` and `e2ee_conv_secret_versions` | preserves historical CKs for old ciphertext after rotation; before rollback confirm no `enc2.` messages/history rows |
| `0050_call_quota` | `call_quota` table (`user_id, period, used_seconds, updated_at`) | monthly voice/video quota; lightweight new table |
| `0051_call_quota_user_limit` | `call_quota.limit_minutes` column (0 = site default, -1 = unlimited) | additive; rolling back loses per-user limits |
| `0052_call_quota_video` | `call_quota.video_used_seconds` column | splits voice/video usage; existing rows default to 0, video usage is lost on rollback |

> All of 0033–0052 run automatically with `MIGRATE=true` (0047–0052 shipped with 0.19.0; future migrations follow `server/migrations/`); back up before upgrading. A schema behind `ExpectedVersion=52` or dirty refuses to start.

> Never run `go test -tags integration ./tests/integration/` against a production database: the integration tests DELETE all business tables first.

---

## 6. Logs & Monitoring

- Structured logs (JSON lines), default to `server/logs/` (`LOG_DIR`) plus stdout
- Rotation & retention: `LOG_RETAIN_DAYS` (default 15 days)
- Request correlation ID: every request line carries `request_id`, and the same value is returned in the `X-Request-Id` response header.
  - With nginx in front, forward its built-in variable (the sample configs set `proxy_set_header X-Request-Id $request_id;` in every proxying location), so nginx access logs and the application's `http` lines share one value;
  - the server only accepts upstream values matching `^[A-Za-z0-9._-]{8,64}$`; everything else (newlines, quotes, over-length) is replaced with a freshly generated value — the header is written verbatim into logs, so skipping validation would enable log injection;
  - when a user reports a problem, ask for the `X-Request-Id` first and then `grep '<id>' logs/app-*.log` (business log lines inside one request do not carry the field yet; timeout/slow-request triage relies on the `http` lines)
- Key events:

| Log keyword | Meaning |
|---|---|
| `mail sent` / `mail send failed` | email delivery result |
| `password reset link` | without SMTP, the reset link only appears here (fetch from logs) |
| `ws slow consumer, closing conn` | a client consumed too slowly and was disconnected |
| `ws disconnected` | connection closed |
| `message recalled` | recall |
| `gorm` | SQL warnings (parameters redacted, values never printed) |

- Health check: `GET /api/health` (no auth)
- Liveness probe: `GET /api/livez` (no auth), always `{"status":"ok"}`, **never touches the database**. Its only job is "is the process still alive and worth restarting"
- Readiness probe: `GET /api/readyz` (no auth). 200 means it can take traffic, 503 means it should be shed:
  - `checks.database`: `ok` / `unreachable` / `unconfigured` (a failed DB ping returns 503)
  - `checks.outbox`: `{state,pending,oldestSeconds}`; `state=lagging` means the oldest pending event is more than 5 minutes overdue (worker stalled or events keep failing), which returns 503. Environments without outbox (synchronous dispatch) omit this check and are never failed by it
  - Each check has a 2-second timeout, so a hung database yields a fast 503 instead of hanging the probe
  - Typical wiring: K8s `livenessProbe: /api/livez`, `readinessProbe: /api/readyz`; docker-compose can keep using `/api/health`
  ```bash
  curl -fsS http://127.0.0.1:8080/api/readyz || echo "not ready — check outbox and the database"
  ```
  Note that `/api/readyz` returning 503 must **not** be wired to restarts — restarting on a brief database outage only slows recovery. Restart conditions belong to `/api/livez` only
- Version info: `GET /api/version`
- agentd: `GET /metrics` (Bearer) exports `agentd_tool_total` / `agentd_tool_errors` / `agentd_active`; Agent SLO lives under `modernchat_agent_slo_*` (runs/duration/first_token/tool_calls/approvals).
- Prometheus: `GET /api/metrics` (requires `Authorization: Bearer <token>` when `METRICS_TOKEN` is non-empty), exporting route-level request counts, online connections, and Outbox `pending` / `processing` / `failed` / `oldest_pending_age_seconds` plus `dispatch_total` / `dispatch_failed_total` / `dispatch_duration_seconds` (histogram). For backlog triage watch `oldest_pending_age_seconds` first — it exposes a stalled worker earlier than raw counts. Counter metrics reuse a 60s TTL cache and carry no `message_id` / `convId` high-cardinality labels
- Duration metrics are **Prometheus histograms**, not sum/count pairs: `modernchat_outbox_dispatch_duration_seconds`, `modernchat_agent_slo_run_duration_seconds` and `modernchat_agent_slo_first_token_seconds` and `modernchat_http_request_duration_seconds{method,path}` all expose `_bucket{le}`. For a mean use `rate(..._sum)/rate(..._count)`; for the tail you must use quantiles, because the mean is flattened by the tail:
  ```promql
  # Agent first-token P95 (5-minute window)
  histogram_quantile(0.95, sum(rate(modernchat_agent_slo_first_token_seconds_bucket[5m])) by (le))
  # Outbox dispatch P99
  histogram_quantile(0.99, sum(rate(modernchat_outbox_dispatch_duration_seconds_bucket[5m])) by (le))
  # P99 for one endpoint (hot-path acceptance; path is the route template, not a real URL)
  histogram_quantile(0.99, sum(rate(modernchat_http_request_duration_seconds_bucket{path="/api/conversations"}[5m])) by (le))
  # Site-wide P95 (all routes merged)
  histogram_quantile(0.95, sum(rate(modernchat_http_request_duration_seconds_bucket[5m])) by (le))
  ```
  Route-level latency is aggregated by `method + path` only, without status codes: status already lives in `modernchat_http_requests_total`, and multiplying another dimension would multiply the series count. Route templates are bounded (low hundreds in practice); past 512 series new routes are dropped and counted in `modernchat_http_latency_dropped_series_total` — **a rising count there means a non-template path leaked in** (for instance `unmatched` recorded with a real URL), not a capacity warning
  Bucket bounds are fixed at `0.01/0.025/0.05/0.1/0.25/0.5/1/2.5/5/10/30/60/120/300` seconds: when a large share of observations lands in `+Inf`, the real latency has outgrown these bounds — revisit the buckets instead of trusting the quantile
- Runtime baselines: `modernchat_goroutines`, `modernchat_heap_alloc_bytes` / `modernchat_heap_sys_bytes`, and DB pool `modernchat_db_pool_open_connections` / `in_use_connections` / `wait_count_total` / `wait_duration_seconds_total`. A steadily rising `wait_count_total` means requests are queuing for a connection (pool saturation); correlate with slow-query logs. All are O(1) reads (`Stats()` / `ReadMemStats`) with no extra queries

### 6.1 Performance & failure baselines (falsifiable acceptance)

Every performance change must be compared against a baseline under the **same load and deployment shape** — averages alone are not evidence. The baseline has three parts:

1. **Microbenchmarks**: `cd server && go test -run '^$' -bench . -benchmem ./internal/middleware ./internal/metrics ./internal/ws`. Covers rate-limit `NormalizeIP` (IPv4/IPv6/invalid), metrics `render`, WS plaintext length validation and fanout routing; compare `ns/op`, `B/op` and `allocs/op` for regressions.
2. **WS load test**: `scripts/baseline-ws.k6.js` (k6 ≥ 0.50, run on a separate load machine, **never against the sole production instance**):

   ```bash
   K6_WS_URL='wss://your-host/ws?platform=k6&clientType=Chrome&appVersion=0.19.0' \
   K6_TOKEN='<logged-in user JWT>' \
   k6 run --vus 100 --duration 2m scripts/baseline-ws.k6.js
   ```

   For 10k VUs set `K6_VUS=10000 K6_START_VUS=50` (requires distributed source IPs). Switch scenarios with `K6_SCENARIO`: `steady_ping` (heartbeat RTT p95/p99 under ramping concurrency), `reconnect` (simultaneous disconnect/reconnect, handshake QPS peak), `drain` (pair with a graceful server shutdown to verify recovery after the 1001 close code). The script only sends `ping`, exercising connection and frame-handling hot paths — **it is not a message-throughput capacity test**.

3. **10k connections on one host (no k6 / load machine)**: `server/cmd/wsbench` connects within the per-account/per-source-IP admission quotas and can emulate many source IPs via `X-Forwarded-For` (requires the server to trust `127.0.0.1`, the default):

   ```bash
   cd server
   go run ./cmd/wsbench -dsn "$DB_DSN" -secret "$JWT_SECRET" \
     -base ws://127.0.0.1:8080 -conns 10000 -ips 600 -hold 20s -pairs 10 -msgs 10
   ```

   Admission caps are `maxConnsPerUser=8`, `maxConnsPerIP=50` and 2 handshakes/s/IP; 10k loopback connections therefore need at least 200 spoofed source IPs (default `-ips 600`) and seeded accounts, otherwise connections start failing at 50 with 403. Output: handshake p50/p95/p99, ping RTT, message-dispatch P99 and failures. `-pairs` is the number of concurrent sender/receiver conversations (two accounts each, samples = pairs×msgs); `-msgs 0` tests connections only.

   **Measured reference (2026-12-15, Windows + MySQL 8.0.19 co-located, loopback)**: `-conns 10000 -ips 600 -hold 10s -pairs 10 -msgs 10 -gap 5s`, several runs per build:

   | Metric | main | merged tree |
   |---|---|---|
   | Successful handshakes | 10000/10000 | 10000/10000 |
   | Handshake p99 | 18.2–34.1ms | 19.5–28.5ms |
   | Ping RTT p99 | 3.6–4.7ms | 4.3–9.0ms |
   | Message P99 (10×10 samples) | 100.1 / 114.9ms | 86.8 / 106.1ms (one 395ms outlier) |

   Result: no handshake failures at 10k; median message P99 106.1ms vs 107.5ms, i.e. −1.4ms, within the <10ms target. The single 395ms run was not reproducible and is recorded as environmental noise. These numbers describe loopback only, not production capacity.

4. **Agent SLO**: `scripts/agent-slo-bench.mjs` triggers `N` `agent.invoke` calls against a conversation with a bound Agent, prints first-delta/total P50/P95/P99 and scrapes `modernchat_agent_slo_*`:

   ```bash
   BASE_URL=http://127.0.0.1:8080 TOKEN='<JWT>' CONV_ID=2 AGENT_ID=1 N=20 GAP_MS=1000 \
     node scripts/agent-slo-bench.mjs
   ```

   Raise the test Agent's `ratePerMin` to ≥60 first (the default 6/min would throttle), and run against a **real AI upstream**. First-token P95 <800ms is the target; if it misses, record the baseline instead of changing the threshold. The 10k WS baseline still uses the k6 script in step 2; Agent SLO does not replace the connection baseline.

5. **Companion observability**: while load-testing, scrape `/api/metrics` and record `modernchat_goroutines`, `heap_alloc_bytes`, `db_pool_wait_count_total` and `outbox_oldest_pending_age_seconds` over time; combine with `scripts/coverage.sh` and slow-query logs for SQL counts.

**Acceptance**: under the same load, send-ACK P99, reconnect traffic, SQL count, heap and goroutine peaks must improve on or match the baseline — not just the mean. Under overload, queues, connections, plugins and DB waits must all be bounded so failures cannot grow resources without limit. Do not fabricate capacity or speedup numbers — no conclusion for scenarios that were not actually run.

```bash
# See what a user did today
grep '"uid":12' server/logs/*.log | tail -50
# See rate limiting & security events
grep -E 'rate|ban|kick' server/logs/*.log | tail -30
```

---

## 7. FAQ

**Q1: A user says the reset email never arrived**
Check the transport first. `MAIL_PROVIDER=smtp` needs `SMTP_HOST/PORT/USER/PASS/FROM` with `SMTP_FROM` equal to `SMTP_USER` (QQ / 163 use **auth codes**); `api` needs `MAIL_API_URL/MAIL_API_KEY`; `ses` needs SecretId / SecretKey / sender address plus a verified sender identity in the Tencent Cloud console. Admin → System Settings → Email has a "Send test email" button that surfaces the error.

Without a mail transport, the reset email is not sent; **tokens and full links are never written to logs** (even with `LOG_RESET_LINK=true`, only the target site scheme + host is recorded). To diagnose, check the SMTP/SES settings and use Admin → System Settings → Email → "Send test email" — do not try to retrieve a token from logs.

**Q1b: Tencent Cloud SES reports `MissingTemplate` / `Simple` errors**
SES `SendEmail` accepts template-based content by default. Leaving a template ID empty uses the `Simple` plain-text channel, which **requires Tencent Cloud permission for non-template sending**. Normal setup uses **two templates**: the verification code template (variables `code` / `minutes` / `email` / `username` / `year`) in "Verification code template ID", and the password reset template (variables `token` / `minutes` / `email` / `username` / `year`) in "Password reset template ID" — no code change needed.

**Q1c: The SES template was rejected at review**
The most common reasons are **a vague business scenario** (one generic template carrying verification, reset and test mail) and **an over-broad variable** (a single `content` variable holding the whole body). Tencent Cloud requires templates to reflect a concrete business case, keeps a variable:text ratio of 1:5 or less, rejects all-variable templates, and requires a deterministic domain in URLs (e.g. `https://your-domain/reset?token={{token}}`) — an entire link placed in a variable is rejected. So **verification and password reset must be separate templates**, with variables limited to short values like `code` / `token`. Triggered mail has no minimum length but the ratio rule still applies. Review usually completes within one business day; the reason shows under Mail Configuration → Templates.

**Q1d: The template exists but sending still says it cannot be found**
Templates and sender domains are **isolated per region**. A server deployed in Hong Kong must use `ap-hongkong`; setting `ap-guangzhou` cannot see a template created in Hong Kong. The sender address must also be verified in the matching region. `SecretKey` is encrypted at rest and must be re-entered after changing `JWT_SECRET`.

**Q1e: Where does the link in the reset email come from**
The site admin hard-codes the site domain and path in the template body (e.g. `https://your-domain/reset?token={{token}}`); the program only fills the `token` variable. This satisfies Tencent Cloud's "deterministic URL domain" rule while keeping the link clickable. SMTP / API transports send the full link assembled by the program.

**Q2: WebSocket won't connect, the console shows 403**
`FRONTEND_URL` doesn't include the actual domain. The browser Origin must match the whitelist **exactly** (no trailing slash). Also, nginx's `/ws` must have `Upgrade` / `Connection` headers.

**Q3: Logged in but instantly logged out / "token invalid"**
`JWT_SECRET` changes on every restart (production refuses to start unset; dev generates randomly). Production must configure it and keep it stable. Admin password resets bump `token_version`, forcing all devices offline.

**Q4: "Username taken", still taken with other names**
Usernames are unique and unchangeable (used for login). Nicknames may repeat.

**Q5: 429 / "too many requests"**
Rate limiting fired. Login, register, messaging and forgot-password each have a tier; wait for the window. **Multi-instance deployments need Redis**, otherwise each instance counts separately. Redis can be configured under "Admin console → System settings", but **a restart is required** for it to take effect (the limiter is created at startup).

**Q5.1: Where is SMTP configured? Does it need a restart?**
Two places; prefer **Admin console → System settings** (hot-applied on save, no restart):
- Configured in the admin console → the database wins and survives restarts;
- Never configured → use the `SMTP_*` environment variables (read at startup).

After configuring you can click "Send test email" to verify; on failure the raw error from the mail server is shown (e.g. `auth: 535 Login fail`), which is faster than digging through logs.

**Q5.2: SMTP / SES stopped working / admin settings all empty after changing `JWT_SECRET`**
Secret fields (SMTP password, API Key, SES SecretKey, Redis password, object storage SecretKey) are stored encrypted with a key derived from `JWT_SECRET`, so **changing `JWT_SECRET` makes them undecryptable**. Re-enter the passwords in the admin console (other fields are unaffected). See §2.1.

**Q6: Plugin upload fails**
Check `PLUGIN_MAX_SIZE` (default 1 MB) and nginx `client_max_body_size` (often 1 MB by default, raise it too). Uploading the same name again counts as an **upgrade**.

**Q7: Forgot the username**
The system offers no username recovery. The site admin resets that user's password in the admin console and tells them offline.

**Q8: Can't access the admin console**
`/admin` requires `role=admin`. Only the **first registered account** is site admin. If the site admin account is lost, the only fix is flipping `users.role` to `admin` in the DB.

**Q9: Integration tests cannot run / show SKIP**
Without reachable MySQL integration tests **fail by default** (also fail when `DB_DSN` / `CI` is set but unreachable); only explicit `MC_ALLOW_DB_SKIP=true` skips them — never use it for a fake green. Correct approach: set `DB_DSN` to a test database (create it first: `CREATE DATABASE modernchat_test`), and use `scripts/coverage.sh` (Linux / macOS / Git Bash), which detects skips and warns.

**Q10: Pages still old after upgrade**
If nginx caches static assets, check whether `dist/assets` filename hashes changed; hard refresh the browser (Ctrl+F5). The frontend is pure static — restarting the backend doesn't refresh pages.

**Q11: Where are avatars stored, will they bloat the DB**
Avatars go through the current Storage now, with only URLs in the DB: local `DATA_DIR/uploads/2026/11/xxx.webp` when no object storage is configured, otherwise the configured bucket / CDN — same path as message attachments. Pre-upgrade data URLs still display and convert on the user's next avatar change. Switching storage does not migrate old avatars, consistent with message attachments.

**Q12: The recovery email link doesn't open**
The link domain comes from `FRONTEND_URL`. In production it must be the real domain, otherwise users land on `localhost`.

**Q13: Plugin panel not showing in the chat area**
The plugin must be **enabled** in "Plugin manager"; plugins taken down globally by the site admin never load even when enabled.

**Q14: Voice / video calls fail or report relay unavailable**
Check Admin → System settings → Voice / video call settings and [Voice / Video Call Server Setup](语音视频通话服务器配置.md):
- No call entry: `site.callEnabled` is off, or no STUN / TURN / voice gateway is configured (`/api/site` shows `call.configured=false`).
- Forced relay without TURN: `GET /api/call/config` returns `forceRelayUnavailable=true` plus `forceRelayReason` (`voicegw_unreachable` / `voicegw_timeout` / `voicegw_rejected` / `turn_config_incomplete` …); raw errors are in the server WARN log (`force relay unavailable`). The client silently retries; if an SFU is configured voice also falls back to SFU, otherwise the call is ended with the reason shown.
- SFU video fails: verify `callSfuUrl` (or `SFU_URL`) is `wss://` and the SFU shares the same `JWT_SECRET` as the site (room-token signing key), and open the SFU signaling port and UDP ICE port range; retry diagnostics are shown on the call overlay via `call.diag`.
- Users see "monthly call quota exhausted": check Admin → Users → call quota (`GET/PUT /api/admin/users/:id/call-quota`) to adjust or reset usage; voice / video defaults are 300 / 60 minutes (0 = unlimited).
- Inspect or drop calls: Admin → Call management (`GET /api/admin/call/connections`, single drop, batch drop).

---

## 8. Pre-launch Checklist

- [ ] `JWT_SECRET` set and ≥32 bytes (production refuses to start unset)
- [ ] `GIN_MODE=release`
- [ ] `FRONTEND_URL` includes the real domain, no trailing spaces
- [ ] `TRUSTED_PROXIES` matches the actual proxy ranges (keep loopback defaults if unsure)
- [ ] `SMTP_*` configured and **verified with a real test email** (or configured under "System settings" and verified with "Send test email")
- [ ] nginx has `gzip on` + `gzip_static on` (build artifacts are precompressed; first screen is about 65 KB)
- [ ] nginx `/ws` has Upgrade headers and `access_log off` (the token is in the query string, so default logs would leave a usable token)
- [ ] nginx sets `X-Frame-Options` / `X-Content-Type-Options` / `Referrer-Policy` (clickjacking and type-sniffing protection)
- [ ] `MIGRATE=false` (prod uses versioned SQL), or confirm migrations ran
- [ ] Backup strategy covers **the database + `DATA_DIR/uploads`** (the latter can be skipped with object storage)
- [ ] nginx `client_max_body_size` ≥ **32 MB** (video default cap is 30 MB; nginx's default 1 MB returns 413 outright. Raising the video cap requires raising this too; leave ~2 MB headroom)
- [ ] Firewall exposes only 80/443; backend 8080 reachable from localhost only
- [ ] `server/.env` not committed (`git check-ignore server/.env` prints a path)

---

## 9. CI & AI PR Review

The repo uses `.github/workflows/ai-review.yml` to install `gatekeeper==0.9.5` from a CNB private PyPI index (the pinned value in the workflow is authoritative), analyze the diff on pull requests, post a Chinese review comment and provide the gate signal. Gatekeeper is a CLI: it never edits code or merges PRs. 0.6.0 added `--fail-closed`, `--incremental`, SARIF, an independent verifier, and dependency scanning for YAML plus `package-lock.json` / `poetry.lock` / `Cargo.lock`; 0.7.0 adds multi-key / multi-endpoint LLM failover with a startup latency probe, DeepSeek thinking levels, language- and framework-specific rules, skill switches, and a wider default rule-file set (including `AGENTS.md`). 0.7.2 records each endpoint attempt (url / error / status / elapsed) into `degraded_reason` on the error path and cuts off slow failures so each endpoint is tried once. 0.9.x switches to an explicit single-model interface (`GATEKEEPER_LLM_BASE_URL` / `GATEKEEPER_LLM_API_KEY` / `GATEKEEPER_LLM_MODEL` are required, extra request parameters go through `GATEKEEPER_LLM_EXTRA`), removes multi-key / multi-endpoint failover and streaming/call-budget tuning, and adds oversize-diff protection (1 MiB default cap, deleted files over 64 KiB are folded), BEFORE/AFTER structured diff, evidence checking and a human-verdict ledger. 0.9.2 fixes missing JSON / SARIF output when there are no local changes, overly broad lockfile detection (any filename containing `lock` was skipped; now only real npm/pnpm/yarn/bun lockfiles are skipped), dependency scanning wrongly skipping lines starting with `+++`, and line-number offsets in BEFORE/AFTER structured diff. 0.9.3 removes the `GATEKEEPER_ACCESS_KEY` soft-lock authentication (the secret is no longer needed); 0.9.4 runs the first pass and the deep-review pass concurrently, verifies critical findings with a 4-way pool shared across findings, reads changed-file context concurrently, overlaps the OSV dependency scan with the model call, and disables the OpenAI SDK's automatic retries explicitly (`max_retries=0`); 0.9.5 turns critical verification into three-state voting (`confirmed` / `denied` / `insufficient_evidence`, downgrading to warning only when any vote is `denied`, keeping an uncertain critical marked "pending confirmation", with vote counts and reasons in `verify_status` / `verify_notes` instead of the finding body), adds `scope=pr` PR-level process / convention observations (no fabricated file/line anchors, shown in their own section and excluded from risk and blocking), slims the comment (metadata line, passing deterministic scans merged into one line, collapsible ignore list, no comment when nothing changed), runs convergence before verification and checks `evidence` per file, and posts line-anchored findings as GitHub inline review comments (on by default, up to 10 per round) plus a finding-ID lifecycle diff against the previous review (resolved / still open). The repo keeps a critical-only gate via `.gatekeeper.yml`.

### 9.1 Setup

1. **Settings → Secrets and variables → Actions → New repository secret**: only `SENSENOVA_API_KEY` is needed (the workflow passes it as `GATEKEEPER_LLM_API_KEY`; SenseNova OpenAI-compatible endpoint; 0.9.x uses a single key with no failover). Gatekeeper 0.9.3 removed `GATEKEEPER_ACCESS_KEY` soft-lock authentication, so the old secret can be deleted.
2. The workflow pins the index `https://pypi.cnb.cool/modern_team/ssc/gatekeeper/-/packages/simple` and version `0.9.5` (kept in sync with both the install step in `.github/workflows/ai-review.yml` and the cache-warm job in `cache-warm.yml`; bump both together). This version requires Python ≥ 3.12, so the workflow pins `3.12` via `actions/setup-python` instead of relying on the runner default.
3. Review rules live in `docs/collaboration/代码审查技能.md`, loaded via `GATEKEEPER_RULE_FILES` from the **base branch**; edit that file instead of the workflow.
4. The gate policy lives in `.gatekeeper.yml` (also read from the base branch): `block_on: [critical]`, `require_approval_on: []`, `max_risk: null`, keeping the "critical-only" gate. 0.4.1 defaults to requiring approval for warnings (exit 4); this file overrides it back to critical-only.
5. The old `AI_REVIEW_API_KEY`, `AI_REVIEW_API_BASE`, `AI_REVIEW_MODEL` and `.pr_agent.toml` are no longer needed.
6. When a model call or execution fails, `--fail-closed` fails the job instead of auto-merging a PR that never got a verdict. 0.9.x uses a single endpoint and a single key, so `GATEKEEPER_LLM_FAILOVER_AFTER` is no longer configured, and failure reasons are still written to the comment and `--json`. The workflow adds two layers of tolerance of its own (Gatekeeper semantics unchanged): before reviewing it probes `${GATEKEEPER_LLM_BASE_URL}/models` with `curl` up to 3 times (5s timeout and 5s interval each, worst-case 25s of waiting; `000` means unreachable while 401/404 count as reachable) and fails fail-closed immediately when unreachable instead of waiting 7 minutes for a timeout; the review itself is retried at most 2 times (10s → 20s backoff) only on "execution error / no verdict in `--json`", and never once a real verdict exists (a critical can never be retried green).
7. The workflow's top-level `permissions` must include `checks: write`: Gatekeeper needs it to read check-runs; without it the logs show 403. `--fail-closed` still blocks the merge, but the gate signal itself is missing.
8. Model parameters are all explicit: `GATEKEEPER_LLM_BASE_URL=https://token.sensenova.cn/v1`, `GATEKEEPER_LLM_MODEL=sensenova-6.9-flash`, `GATEKEEPER_LLM_EXTRA` is chosen per changed path by the reasoning-tier step: `{"reasoning_effort":"low","timeout":180}` for high-risk paths, `{"reasoning_effort":"none","timeout":120}` otherwise (thinking disabled to cut reasoning tokens; per-tier request timeouts avoid wasting 300s on long prompts; since 0.9.4 SDK-level retries are disabled and failures are thrown as-is for the workflow to retry as execution errors); `GATEKEEPER_FILE_CONTEXT=0` is kept; the second deep-review pass is toggled dynamically by the reasoning-tier step (`GATEKEEPER_DEEP_REVIEW=1/0`, see §9.2), and `GATEKEEPER_VERIFY_PASSES=3` requires three votes to confirm a critical candidate, reducing light-model false positives. The 0.8.x `GATEKEEPER_LLM_TOTAL_SECONDS` / `CALL_SECONDS` / `FAILOVER_AFTER` / `REASONING_EFFORT` variables and multi-key chain no longer exist in 0.9.x. The `ignore` list in `.gatekeeper.yml` is read from the base branch and skips docs / generated copies (`CHANGELOG.md`, `docs/**`, `website/public/content/docs/*.md`, `website/public/content/docs/en/*.md`, `website/public/content/plugins/**`, `contracts/*.sha256`) plus test files (`**/*_test.go`, `**/*.test.ts`, `**/*.spec.ts`, `web/e2e/**`, `**/__tests__/**`); doc consistency is checked mechanically by CI's `repo` job and tests by CI unit/race tests, while all production code is still reviewed. Oversized diffs over 1 MiB return 2 without calling the model (`GATEKEEPER_MAX_DIFF_BYTES`).

### 9.2 Triggers & behavior

- Triggers on project-member same-repository PRs (`opened` / `reopened` / `ready_for_review` / `synchronize`); draft, Bot and fork PRs are skipped.
- `Merge Authorization` is a required check: it only passes for same-repository PRs authored by a `DEVELOPERS` project member. Fork / external PRs fail immediately and never enter AI review or auto-merge.
- Runs `gatekeeper review --ci --fail-closed --json`: posts an idempotent Chinese comment and emits machine-readable JSON with degradation reasons and coverage.
- 0.9.4 concurrency and request reuse: the first pass and the deep-review pass run concurrently (merged and deduplicated by `finding_key`), critical verification shares a 4-way pool across findings, changed-file context is read with 4-way concurrency, the OSV dependency scan overlaps the main model call, GitHub fetches PR metadata and diff concurrently while comment ids are reused, baseline config / ledger / rules reads are concurrent, and OpenAI SDK retries are disabled (`max_retries=0`).
- 0.9.5 comment and gate details: the comment starts with a metadata line (version / model / degraded stages); passing deterministic security and dependency scans collapse into one line; an ignore list of more than 3 files folds into a `<details>` block; when the diff is empty, everything is ignored, or an incremental run has no new changes, no comment is posted (the previous comment stays where it is). PR-level process / convention observations are emitted with `scope=pr` in their own section and do not affect risk or blocking. On GitHub, line-anchored critical / warning findings are also posted as inline review comments (up to 10, requires `pull-requests: write`; replying `gatekeeper ignore gk-xxxxxxxx` inline works too), and the main comment ends with a finding-ID comparison against the previous review (resolved / still open; optional, failures only record a degradation). Note that the verifier's full-file context comes from the changed-file context; this workflow keeps `GATEKEEPER_FILE_CONTEXT=0`, so verification normally only sees the diff excerpt.
- Incremental review: the workflow reads the `审查对象` head from the latest `## Gatekeeper AI 审查` comment and the Gatekeeper check-runs (job `Gatekeeper` and CLI `gatekeeper`) on that commit; only when the head changed and all of them are `success` does it set `GATEKEEPER_INCREMENTAL=true` (reviewing only previous head..current head). If the previous review had critical findings, failed, was cancelled, or no review comment exists yet, the workflow always runs a full review so unresolved blockers cannot be bypassed by reviewing only the new commit. The first review is always full; on force-push compare failures Gatekeeper itself falls back to full review and records a degradation note.
- Reasoning tiering: the workflow inspects the PR file list (`GATEKEEPER_DEEP_REVIEW_PATHS` is job-level env, shared by the second deep-review pass and reasoning tiering) — it first filters out pure docs / mirrored content / tests / lockfiles via `GATEKEEPER_NON_CODE_PATHS` (`*.md`, `*.txt`, `*.sha256`, `CHANGELOG.md`, `docs/*`, `website/public/content/**`, `*_test.go`, `*.test.ts`, `*.spec.ts`, `web/e2e/**`, `**/__tests__/**` and lockfiles), with `.github/**`, `.gatekeeper.yml` and the review-rules checklist always exempt from that filter; production code hitting `GATEKEEPER_DEEP_REVIEW_PATHS` gets full reasoning (`reasoning_effort=low`) plus the second deep-review pass (`deep=1`), while `GATEKEEPER_FULL_REASONING_EXTRA_PATHS` (`.github/**`, `agentd/**`, `web/src/optional/**`, `.gatekeeper.yml`, `docs/collaboration/代码审查技能.md`) gets `low` without the second pass (`deep=0`); all other PRs (UI components / website / docs / tests / dev scripts / plugin examples, etc.) take the fast tier (`reasoning_effort=none`, thinking disabled, single main pass). A backend PR that only adds tests or a changelog no longer pays the ~7-minute double-pass cost. Most completion tokens on a single pass are reasoning tokens (measured 10k-20k), so the fast tier cuts 2-4 minutes to tens of seconds. Combined with `.gatekeeper.yml`'s `ignore`, PR #255 shrank from 11 reviewed files (~54k-character prompt) to 3 production-code files, removing the deep pass's 300s timeout caused by a long prompt. Doc consistency is covered by CI's `repo` job and tests by CI unit tests; all production code is still reviewed, and deterministic security scan, dependency scan and the 3-vote critical verification are unchanged, while an unavailable file list falls back to full reasoning plus deep review (fail-safe); if the fast tier produces no valid verdict, the review retries immediately once with `reasoning_effort=low` without consuming a retry attempt, so the speed tier can never break the gate. If a path needs deeper review, add it to the job-level `GATEKEEPER_FULL_REASONING_EXTRA_PATHS` to restore low reasoning (deep paths still add the second pass).
- Exit codes: 0 = review completed with no critical findings; 1 = critical findings, or (under `--fail-closed`) an execution/config error, blocking merge; 2 = the observed exit code for execution errors under `--fail-closed` (a network timeout on 0.9.x lands here; the 1 previously documented came from pre-0.9.0 builds); since 0.9.3 access-key authentication is gone, so there is no exit code 3. Retry decisions never look at the exit code, only at `verdict` in `--json`: a missing verdict or `UNKNOWN` is retryable (execution error / unparseable output), while any concrete non-UNKNOWN verdict is final even when `degraded` is true (incremental fallback, deep-review unavailability), so a critical is never retried green and tokens are not wasted.
- Upstream model network flakiness (`APITimeoutError` / `ConnectTimeout`, usually `token.sensenova.cn` being unreachable from GitHub runners) no longer turns the gate red on the first try: reachability is probed first (up to 3 × 5s timeouts with 5s intervals, worst-case 25s), then up to 2 retries with 10s → 20s backoff; only when all fail does the gate block fail-closed and ask for a re-run. The job `timeout-minutes` is 40, enough for a fast-tier fallback plus 2 attempts (per-request cap: 180s full tier, 120s fast tier; normal reviews complete in about 2 minutes).
- The deep (second) review pass runs only when the reasoning-tier step outputs `deep=1`, i.e. production code hits `GATEKEEPER_DEEP_REVIEW_PATHS` (`server/internal/**`, `server/cmd/**`, `server/migrations/**`, `contracts/**`, `web/src/core/**`, `web/src/types/proto.ts`, `web/src/stores/e2ee.ts`, `deploy/**` — the auth / session / outbox-delivery / cross-client contract / E2EE / security-config surface); otherwise a single pass with the review comment annotated “second pass skipped”. Add a path to that variable in the workflow to re-enable a deep pass for a specific PR (glob semantics: `**` crosses directories, `*` is single-level, patterns are anchored — same as `.gatekeeper.yml`'s ignore).
- Why `--fail-closed`: plain `--ci` degrades execution errors to success, so during an upstream model outage a PR could be auto-merged without a review verdict. Failing and re-running is preferred; the admin bypass remains the break-glass path.
- There is no separate comment-scraping gate anymore: critical decisions come from Gatekeeper CLI only.
- A new push cancels the previous run (`concurrency`) to control duplicate cost.
- Head-branch cleanup runs in `delete-merged-branch.yml` after `AI PR Review` via `workflow_run`, with a 6-hour scheduled fallback. Do not make the Auto Merge job poll for the merge, or its own in-progress check keeps the PR UNSTABLE.
- `Auto Merge` now runs in parallel with Gatekeeper (no `needs: review`): as soon as the PR event fires it calls `gh pr merge --auto --squash` to enable native auto-merge; whether the PR actually merges is still decided by the ruleset's required checks (Gatekeeper, Merge Authorization and the four CI jobs all green), so it never merges before review passes and merges right after Gatekeeper succeeds (saving the 10-15s it used to take to schedule this job after review finished). Native required approvals are 0; admins keep a break-glass bypass.
- The ruleset disables `required_review_thread_resolution` so ordinary AI comments/suggestions do not block; actual bug blocking is handled by the Gatekeeper job.
- The `server` job's static analysis chain: `gofmt -l` (any unformatted file fails) → `go vet ./...` → `staticcheck ./...` (pinned to `honnef.co/go/tools@v0.8.2`) → `go test -race ./...` → integration tests. `staticcheck` covers what `go vet` does not: unused functions/fields (U1000), assigned-then-unread values (SA4006), always-true comparisons (SA4000 — typically assertions written as `if f() == f()`), and capitalized error strings (ST1005). The version is pinned because analyzer upgrades introduce new checks and must not silently change the gate; bumping it belongs in its own PR that states which new detection class it adds.
- The `e2e` job runs the frontend Playwright smoke (`web/e2e/`): all `/api` calls are stubbed and no MySQL or backend process is needed; it only checks "the app boots in a real browser + unauthenticated access control + no uncaught errors". On failure it uploads the trace from `web/test-results`, replay locally with `npx playwright show-trace <zip>`. **New jobs are not in the required ruleset by default**; add it to the repository Ruleset's required checks for it to actually block merges
- The `filter` job in `ci.yml` triggers app groups conditionally on the changed paths (PRs only): `server/`, `contracts/` → backend (Go); `web/`, `contracts/` → web + E2E; `website/` → official site; `agentd/` → Rust agentd; `deploy/` → nginx; `.github/` changes are refined by file: modifying workflow definitions only (`*.yml`, except `ci.yml` itself) does not force all groups (application code is unchanged, so runners are freed for Gatekeeper; the workflow itself, Gatekeeper and the always-on `repo` checks still run), while changes to `ci.yml` or other unknown `.github/` paths still force all groups (fail-safe); pushes to main always run everything. A skipped job reports “Success” and does not block required checks (official GitHub semantics), and all six required check names are still reported on every PR. Do **not** restructure this into multiple `on.pull_request.paths`-triggered workflows: if a whole workflow never runs, its checks are never reported and the PR stays red forever; any filter failure (e.g. the diff cannot be computed) falls back to all groups on, matching the old full-run behaviour
- CI time and caching: `actions/setup-go` in the `server` job and `release.yml` now sets `cache-dependency-path: server/go.sum` (the repo root has no go.sum, so it used to report `Restore cache failed: Dependencies file is not found` and start with a cold Go module/build cache every run, recompiling all dependencies for `go vet` / `staticcheck` / `go test -race`); MySQL health-interval 5s→2s; `merge-authorization.yml` enables `cancel-in-progress` so rapid pushes cancel stale authorization runs instead of queueing. Gatekeeper CLI installation uses an actions/cache wheelhouse: the default-branch `cache-warm.yml` workflow (weekly Monday schedule + manual `workflow_dispatch`) warms `~/.cache/gatekeeper-wheels`, and `ai-review.yml` restores it and runs `pip install --no-index --find-links` locally (about 26s→4s per run), falling back to an online download when the cache is missing. Because auto-merge uses GITHUB_TOKEN and merging does not trigger push workflows, warming cannot live in an `if: push` job in `ci.yml`; run `gh workflow run cache-warm.yml --ref main` once to seed immediately (and after Gatekeeper version bumps).

### 9.3 CodeQL code scanning

The repo uses `.github/workflows/codeql.yml` (advanced setup) for `go`, `javascript-typescript` and `actions`.

- Go uses `build-mode: manual` with `go build ./...` in `server/`. Default-setup autobuild cannot find the module in a subdirectory and reports "Go files were found but not processed", leaving the Go analysis empty.
- CodeQL default setup is disabled (`state=not-configured`) so the same language is not analyzed twice; delete the workflow before re-enabling default setup.
- Runs on pushes to `main`, PRs targeting `main`, the weekly Monday 03:17 UTC schedule, and manual `workflow_dispatch`. CodeQL results are not merge gates; the gates remain Gatekeeper + Merge Authorization + the four CI jobs.
- To refresh the default-branch baseline: pushes created by auto-merge use `GITHUB_TOKEN`, which does not trigger `push` workflows (same for CI on `main`). Run `gh workflow run codeql.yml --ref main` after merging; otherwise the next refresh waits for the weekly schedule.

### 9.3 Cost & boundaries

- Each review consumes model tokens; large diffs may be truncated, with uncovered files reported in the comment and JSON. Prefer small PRs.
- `GATEKEEPER_ACCESS_KEY` was removed in 0.9.3 (the old secret can be deleted); only `SENSENOVA_API_KEY` is needed, and without it model calls fail closed under `--fail-closed`.
- Execution errors (network / schema-invalid model output) degrade to pass under `--ci`, but are marked for manual review.

### 9.4 Dependency and standard-library vulnerability scanning (govulncheck)

The `server` job runs `govulncheck@v1.11.0 ./...` right after `go vet`; any finding fails the job, so it is part of the merge gate.

- **Why the scanner version is pinned**: a scanner upgrade must not silently change the gate policy. Bump `govulncheck` in its own PR and state which new detections it adds.
- **Why the default source mode**: it only reports vulnerabilities reachable from code that is actually called. Dozens of transitive modules exist; `-scan=module` would flood the gate with CVEs that are never invoked, and people would quickly start ignoring it.
- **How to fix**: a `Standard library` finding means bumping the `go` directive in `server/go.mod` (CI's `setup-go` reads `go-version-file`, so that also upgrades the pipeline toolchain); a module finding means `go get <module>@<fixed>` followed by `go mod tidy`.
- **Reproduce locally**:
  ```bash
  cd server
  go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
  ```
- **First run (2026-12-18)**: five standard-library vulnerabilities were found (GO-2026-7037 / 7039 / 7049 / 7051 / 7052, reachable through `net/http`, `mime/multipart` and `golang.org/x/net`'s HTTP/2 code), all fixed in `go 1.26.12` and `golang.org/x/net@v0.64.0`; both are now bumped and a re-scan reports `No vulnerabilities found`.
- **Caveat**: `govulncheck` needs the online `vuln.go.dev` database, so air-gapped build machines will fail it outright. Run it in CI (which has egress) rather than inside offline release scripts.

### 9.5 Workflow logs & troubleshooting

The following 7 workflows (`ci.yml` / `ai-review.yml` / `merge-authorization.yml` / `delete-merged-branch.yml` / `release.yml` / `codeql.yml` / `cache-warm.yml`) emit consistent, detailed Chinese logs (for logs and troubleshooting of the pre-release pipeline `prerelease.yml`, see [Pre-releases](docs/ops/预发行版.md)):

- **Run context**: the first step of every job is `日志：运行上下文`, folded via `::group::`, printing UTC time, workflow and job, event and action, PR number/author/head, ref/sha, run id and runner OS/arch; it also records the job start timestamp for the closing step's elapsed-time calculation.
- **Decision evidence**: the `ci.yml` filter prints the changed-file count (up to 100 listed) plus each of the six app groups, its true/false value and the first matching path, and states the reason when an error falls back to running everything; `ai-review.yml` prints the incremental-review baseline/decision, the reasoning-tier matched file and glob, and the effective Gatekeeper configuration (the API key is only reported as configured / missing); `merge-authorization.yml` prints the author and allowlist decision; `delete-merged-branch.yml` prints each poll and the delete/skip reason per branch; `release.yml` prints the tag/CHANGELOG versions, packaging duration and the artifact list passed to `gh release create`.
- **Key step timing**: every Gatekeeper attempt (including retries), wheelhouse install/download, release packaging and toolchain versions log their elapsed time or version.
- **Result summary**: every job ends with `日志：结果汇总` (`if: always()`), printing status/elapsed time/event/commit/run link and writing a summary table to `$GITHUB_STEP_SUMMARY` (shown at the top of the Actions run page).
- **Where to look**: on failure, check the Step Summary status and elapsed time first, then expand the `::error::` / `::warning::` annotations and the output of the first failed step.
- **No secrets in logs**: `SENSENOVA_API_KEY` is only reported as configured or missing; `DB_DSN` is masked to `user:***@...` in the `server` job's environment step.
- **Self-check after editing workflows**: run `bash -n` on every `run:` script locally, and keep `${{ }}` in `env:` / `with:` / `if:` — never interpolate it directly into shell scripts (both an injection surface and a shell syntax error source).

## 10. Agent WASM tool sandbox (agentd)

`agentd` is a standalone tool-execution process for Agent WASM tools (currently the `echo` allowlist), keeping model tool execution away from Hub CPU/memory. The main service calls it via `AGENTD_ADDR` + `AGENTD_TOKEN`; without them, `sandbox_echo` returns "agentd not configured" while the built-in `conv_search` / `conv_send` are unaffected.

**Deployment** (same host / container network, loopback or internal only):

```bash
cd server
go build -o bin/agentd ./cmd/agentd
mkdir -p /var/lib/modernchat/agent-tools
# Any WASI module implementing stdin -> stdout; example with Go:
GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 \
  go build -o /var/lib/modernchat/agent-tools/echo.wasm ./path/to/echo
AGENTD_TOKEN='<same random string as the server>' \
AGENTD_ADDR=127.0.0.1:8091 \
AGENTD_WASM_DIR=/var/lib/modernchat/agent-tools \
AGENTD_ALLOWED_TOOLS=echo \
AGENTD_MAX_MEMORY_MB=64 AGENTD_MAX_CONCURRENCY=8 \
  ./bin/agentd
```

Server-side config:

```bash
AGENTD_ADDR=127.0.0.1:8091
AGENTD_TOKEN=<the same random string>
AGENTD_TIMEOUT_SECONDS=15
```

**Rust + Wasmtime build (pilot)**

The same process boundary also has a Rust + Wasmtime implementation (repo-root `agentd/`), the first pilot for bringing Rust into the stack. Its HTTP contract, `AGENTD_*` environment variables and three metric names are item-for-item identical to the Go build, so **the main service can switch or roll back without any change**; the sandbox boundary is unchanged and the differences are execution-surface only: modules are cached in-process by mtime and warmed up at startup (replacing a module no longer needs a restart), each tool has one compile lock (a concurrent cold start compiles once), the cache holds an `InstancePre` (no repeated import linking per execution), timeouts use Wasmtime epoch interruption (100 ms granularity), the memory cap uses `StoreLimits`, and on SIGTERM it stops accepting and waits for in-flight executions to finish (matching the Go build's `srv.Shutdown`). See `agentd/README.md` for the build, the difference list and the security boundaries.

```bash
cd agentd
cargo build --release
AGENTD_TOKEN='<the same random string as the main service>' \
AGENTD_ADDR=127.0.0.1:8091 \
AGENTD_WASM_DIR=/var/lib/modernchat/agent-tools \
AGENTD_ALLOWED_TOOLS=echo \
  ./target/release/agentd
```

- Rollback: point `AGENTD_ADDR` back at the Go build, or just stop the Rust process (`sandbox_echo` then returns "agentd not configured" while the built-in `conv_search` / `conv_send` keep working).
- During the pilot the Rust artifacts are **not** part of the release package, and `scripts/check-version.sh` does not check its crate version (the product version baseline is still `CHANGELOG.md`).
- Building on Linux needs a C toolchain (Wasmtime's fiber build script invokes `cc` + `make`); the CI `Rust agentd pilot` job runs `fmt` / `clippy` / tests and builds the sample WASI tool.

**Security boundaries**
- Bind agentd only to loopback/internal interfaces, never the public internet; an empty token makes the process refuse to start.
- Each execution gets a fresh Runtime, a 64 MiB memory cap (configurable), a 10s default timeout (configurable), an 8-slot concurrency gate (configurable) and a 64 KiB output cap; WASI has no network or host filesystem access by default.
- Tool names allow only `[a-z0-9_-]{1,64}` and module paths must stay under `AGENTD_WASM_DIR`; the Go build needs a restart after replacing a module (the compilation cache keys on bytecode, so versions do not mix), while the Rust build recompiles on mtime change without a restart — a failed compile drops the cache entry instead of serving the old module.
- `sandbox_echo` is `external` risk and still requires human approval; rejection/timeout never executes it.

**Observability and triage**
- `GET /healthz` is an unauthenticated probe; `GET /metrics` (Bearer) exports `agentd_tool_total` / `agentd_tool_errors` / `agentd_active`.
- Failure logs contain the tool name and error, never the input body; the main service only sees "sandbox execution failed".
- Common failures: missing module (tool name vs filename), non-WASI module (no `_start`), memory/timeout limit, concurrency full (no slot within 1s → "agentd busy").

## 11. MCP external tool sources

ModernChat can use admin-configured MCP servers (Streamable HTTP, JSON-RPC 2.0) as Agent tool sources. At startup it performs `initialize` + `tools/list` per server and registers tools as `mcp_<server>_<tool>`; a failed discovery only skips that server and never blocks the main service.

**Configuration** (one server ≤ 30 lines of JSON):

```bash
MCP_SERVERS='{"servers":[
  {"name":"weather","url":"https://mcp.example.com/mcp","token":"<optional>",
   "allowedHosts":["mcp.example.com"],"timeoutSeconds":15}
]}'
```

- `name`: `[a-z0-9_-]{1,32}`, globally unique; prefixes tool names.
- `url`: full `http(s)` endpoint; the host **must match `allowedHosts`** (supports `*.example.com`); the first hop and every redirect are rechecked. Private addresses require `allowPrivate=true` (off by default).
- `token`: optional Bearer, stored server-side only, never logged.
- `risk`: defaults to `external`; only `external`/`write` are accepted — MCP tools always require human approval, even if the server claims read-only.
- `timeoutSeconds`: default 15, capped at 120.

**Security boundaries**
- MCP requests reuse `plugin.SafeRequestFull`: dial-time SSRF and DNS-rebinding protection, per-hop redirect whitelist, 4MB response cap.
- Tool arguments/results are untrusted; results are only fed back to the model, never concatenated into HTML.
- MCP outages/timeouts/protocol errors affect only that tool call; the Agent receives an error result and can continue. Chat stays available.

**Triage**
- Startup logs `MCP tools discovered` with server/tool counts; failures include the server name and error.
- Common failures: `allowedHosts` mismatch, TLS/DNS, MCP version mismatch, `tools/call` returning `isError`.
- Restart the main service after changing `MCP_SERVERS` (tools are discovered at startup).
