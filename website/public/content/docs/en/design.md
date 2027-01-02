# ModernChat Design Doc v3 (Plugin-based Web Chat Platform)

> Status: **Finalized and fully implemented (2026-10-24)**. Both `web/` and `server/` are implemented per this document; API fields and acceptance criteria defer to [`后端需求规格.md`](后端需求规格.md) (that document completes request/response fields, validation rules, error codes and DoD).
>
> Key v3 decisions:
> - Positioned as a **plugin-based chat platform**: the kernel only does connection + plain-text message pipeline + plugin container; every other capability is a plugin.
> - Plugins adopt **Option A: Declarative UI** — plugins only produce data/UI descriptions; the host renders them with whitelist components, plugins never touch the DOM.
> - A unified `conversations` table (direct/group isomorphic); JWT adds `token_version` for active revocation; SSRF protection, rate limiting, idempotency and deployment architecture added.

---

## 1. Product Positioning & Scope

### 1.1 One-liner

A **frontend-backend separated, plugin-first** web chat platform. Usable out of the box: accounts, friends, direct/group chats, text + image + audio + video messages; users can also write and install their own JS plugins to add emoji, themes, bots, mini-games and any other capability to the site.

### 1.2 Kernel vs Plugins (everything is a plugin)

**Kernel (cannot be disabled)**
- Accounts: register/login/password recovery, JWT, bans, token revocation
- Friends, conversations (direct/group), **text / image / audio / video messaging**, message roaming, favorites, WebSocket pipeline
- File storage (local disk or S3-compatible object storage)
- Plugin runtime: loader, permission model, event bus, declarative UI renderer, sandbox
- Site admin console, plugin takedown and restore

**Plugins (installable & removable — remove them and you're back to "text + image + audio + video")**
- Emoji reactions (react to a message with an emoji), Markdown rendering, notification sounds, auto-reply bots, weather panels, mini-games, custom message-type rendering, etc.

> Custom sticker **sending** is kernel (`msgType=sticker`), not a plugin capability — like image/audio it is a basic means of communication.

> Images and audio are IM fundamentals, so they live in the kernel; this also keeps the "plugin" positioning purer — enhancement and play, rather than filling in basic capabilities.

### 1.3 In scope / out of scope

**In scope (IM fundamentals + plugin runtime)**
- Accounts (bcrypt + JWT + password recovery / email verification code), friends (search/apply/accept/delete), block and report
- Direct chats, groups (create/search/join/invite/invite link/leave/members), initial public group, conversation list (last message + unread + archive)
- Read receipts, unread counts, recall (time limit configurable in the admin console; the tip is auto-removed after 3 minutes), message editing (**within 5 minutes, text only**), "peer typing", online/offline, delivered/read status, multi-device read sync
- **Image / audio / video messages** (images compressed before send; video picks a local file, default ≤30 MB, inline playback with the native player), message favorites, forwarding, delete-for-me, clear history
- Group admin (rename / group avatar / kick / transfer / admins / member mute / mute all / group announcement / group files), site admin console (ban/unban/reset password/global plugin takedown/system settings/backup/online update)
- Plugin sandbox + declarative UI + permission whitelist + upload/URL install + same-name upgrade + server-side TypeScript transpilation
- UI: Chinese/English switch, light/dark/system theme, drag-resizable regions and drawer form, PWA, desktop notifications / Web Push
- Ops: maintenance mode, login lockout, registration invite codes, sensitive words, Prometheus metrics, database backup, orphan file cleanup
- **End-to-end encryption (E2EE, enabled by default)**: per-conversation AES-256-GCM keys (escrowed server-side by default, globally switchable via `e2ee.enabled`), text/chatcard bodies sent as an `enc1.` envelope; media/file messages carry plaintext URLs and are not encrypted; legacy X25519 identity wrapping remains as a compatibility path; design and degradation matrix in §13.28
- **Login enhancements**: 2FA (TOTP / email / recovery codes on every login path), QR login, login session management, SSO and site-owner transfer
- **Agent runtime**: streaming conversation Agents, hash-chain audit, built-in tools with human approval, WASM sandbox `agentd`, MCP external tool sources, on-device Agent in E2EE conversations, Agent market deep links and cross-conversation workflows (§13.31–§13.40)
- **Reliable message delivery**: `message_outbox` written in the same transaction + at-least-once background worker, dead-letter list & replay, bounded async queue; single-instance decision in ADR-0001

**Out of scope (v2)**
- Full horizontal scaling (Redis shared rate limiting and cross-instance kicks exist, but outbox fan-out remains single-instance — see ADR-0001), image multi-select, Agent monthly-partition archive / multi-tenant sandbox isolation. One-to-one voice / video calls and group voice calls are implemented (WebRTC: media via P2P / TURN / SFU; signaling and call state remain single-instance memory).
- Advanced video capabilities: capture-and-send, frontend transcoding/compression, poster frame, playback progress memory
- Horizontal scaling (single instance this phase, see §9)

---

## 2. Tech Stack

| Layer | Choice | Notes |
|---|---|---|
| Frontend | Vue 3 + Vite + TS + Pinia + Vue Router | Fully separated from the backend |
| UI | **UnoCSS + in-house `components/ui/Ui*`** | 18 `Ui*` controls cover the whole UI (tables, pagination, form field shell); **no third-party component library** (TDesign removed 2026-12-19, Naive UI removed 2026-12-27); see §2.1 |
| Icons | local `components/ui/icons.ts` | 24×24 inline SVG icon set (39 icons), no external icon package |
| Long lists | `vue-virtual-scroller` | Virtual scrolling for message streams |
| Realtime | Native WebSocket wrapper | Heartbeat + reconnect |
| Backend | Go 1.26+ / Gin | `go 1.26.0` in `go.mod`; the dependency chain does not allow a lower version |
| WS | `github.com/gorilla/websocket` | |
| DB | MySQL 8.0 / GORM, utf8mb4 | |
| Auth | JWT HS256 (7 days), with `token_version` | |
| Password | `golang.org/x/crypto/bcrypt` | |
| Rate limit | `golang.org/x/time/rate` | In-memory token buckets |
| Migrations | Dev: AutoMigrate; prod: `golang-migrate` versioned SQL | |

**Single-machine performance targets**: 10k+ concurrent WebSocket connections; single-message end-to-end P99 < 100ms; history pagination < 20ms.

### 2.1 UI choice notes

**Current state: the whole UI is built from UnoCSS atomic classes plus the in-house `Ui*` control layer. There is no third-party component library; TDesign (2026-12-19) and Naive UI (2026-12-27) have both been fully removed.**

Early on the whole site used `tdesign-vue-next`, but two real problems led to a gradual migration:

1. **Uncontrollable styles**: changing a button's height/radius required overriding multiple layers of TDesign internal selectors, and broke easily on upgrades.
2. **Bundle size**: with TDesign imported in full the chunk reached 1,371 kB.

The migration landed in two stages:

| Stage | Replaced | Result |
|---|---|---|
| A | Button / Input / Tag / Badge | 12 files |
| B | Dialog / Popup / Drawer | 11 overlays |
| C | Select / Slider / Switch / Checkbox / InputNumber / Tooltip | 14 files |
| D | Remaining components moved to Naive UI: auth/forgot `NForm`/`NFormItem`, admin `NDataTable`/`NPagination` (wrapped as `NaiveTable`), declarative `NButton`/`NInput`/`NCheckbox`/`NSwitch`/`NDivider`/`NSelect` | `tdesign-vue-next` and `tdesign-icons-vue-next` removed; icons replaced by local `components/ui/icons.ts` |
| E | Drop the library entirely: auth/forgot forms → `UiFormField` + in-house validation, admin tables → `UiTable`/`UiPagination`, declarative nodes → `Ui*` controls | `naive-ui` removed (21 transitive packages); forms, tables, pagination and field shells are all in-house |

**Key constraints**:

- **Colors/radii/font sizes/motion always go through tokens**: `--td-*` is now owned by the project in `assets/tokens.css` (same prefix kept for 600+ existing styles and the plugin `api.theme.apply` contract that only allows `--td-*`), and `--mc-*` holds project-owned font sizes, radii, durations, easing, shadows and materials. Controls and pages read the same variables, so there is no longer a second palette to keep in sync.
- **Controls are imported on demand; no global plugin**: every UI control is a named import inside the SFC (`components/ui/Ui*`), never `app.use`, so the entry bundle carries no component-library runtime.
- **UnoCSS's `/alpha` modifier does not work on CSS variables**: when a tint is needed, use the `*-soft` / `*-line` steps predefined in `uno.config.ts` with `color-mix`; do not write `bg-success/12`.
- **In-house buttons must use `border-none`**: `<button>` carries browser default borders and a gray background, which become a "white ring/white block" in dark mode.
- **Plugin whitelist renderers** (§8.2) live in `components/declarative/`, decoupled from host controls; plugins depend on no concrete component library.
- **Theme**: switched via `:root[theme-mode="dark"]`, tri-state "system/light/dark"; an inline script in `index.html` presets it to avoid a dark-mode white flash.
- **Bilingual**: `vue-i18n`, defaults to the browser language and is switchable (`localStorage` persistence); all UI copy lives in language packs; Chinese server errors are translated by a frontend mapping table.

---

## 3. Architecture

```
┌──────────────────────────────────────────────────────┐
│ Browser                                              │
│  ┌────────────────────────────────────────────────┐  │
│  │ Vue host app (incl. plugin host)                │  │
│  │  conversation/message UI  │  declarative renderer│  │
│  └───────────────┬────────────────────────────────┘  │
│  ┌───────────────┴────────────────────────────────┐  │
│  │ Plugin sandbox iframes × N (sandbox, no origin) │  │
│  │  pure logic, postMessage carries data/UI JSON   │  │
│  └────────────────────────────────────────────────┘  │
└───────────┬───────────────────────────┬──────────────┘
            │ REST /api (JSON)          │ WebSocket /ws
┌───────────┴───────────────────────────┴──────────────┐
│ Nginx: static hosting + /api reverse proxy + /ws      │
│        upgrade                                        │
└───────────────────────────┬───────────────────────────┘
┌───────────────────────────┴───────────────────────────┐
│ Go service (single instance): Gin + Hub(sharded) +    │
│ plugin service                                        │
└───────────────────────────┬───────────────────────────┘
┌───────────────────────────┴───────────────────────────┐
│ MySQL 8.0: users / conversations / conversation_members│
│           messages / user_conversations / friends /    │
│           plugins / password_resets                    │
└───────────────────────────────────────────────────────┘
```

---

## 4. Directory Structure

```
modernchat-new/
├── docs/                   design / backend spec / frontend tech plan / ops manual / UI design / plugin dev / protocol body
├── deploy/                 nginx.conf.example (bare metal)  nginx.compose.conf (containers)
├── contracts/              cross-client contract gold samples (ws-frames.json / rest-samples.json + .sha256)
├── agentd/                 Rust + Wasmtime build of the Agent tool sandbox (pilot): same HTTP contract as server/cmd/agentd
├── website/                Marketing site (landing / docs / plugin & Agent market)
│   ├── public/content/     docs copies / plugins copies, index.json, agents.json
│   └── scripts/            sync-docs.sh / sync-docs.ps1 / check-docs-sync.mjs
├── plugins/
│   ├── examples/           user plugin examples (weather / dice / word-count / conv-stats / search-kit / page-kit / ai-chat / power-kit / markdown) + server-plugin manifest
│   ├── server-examples/    WASM server plugin examples (host-kit / qr-kit)
│   └── agents.json         single source for the Agent market
├── scripts/                install.sh / package-release.sh / update.sh / update-release.sh / uninstall.sh / coverage.sh /
│                           dev-plugin.mjs / sync-plugins.mjs / check-contracts.mjs / check-version.sh / baseline-ws.k6.js / agent-slo-bench.mjs
├── docker-compose.yml      MySQL + backend one-command environment
├── server/
│   ├── go.mod  .env.example  Dockerfile
│   ├── migrations/                 versioned SQL (0001…0052, production, ExpectedVersion=52)
│   ├── tests/integration/          integration tests (//go:build integration)
│   ├── data/uploads/               uploaded media (local storage; gitignored)
│   ├── cmd/server/main.go / cmd/agentd/ (Go + wazero) / cmd/wsbench/
│   └── internal/
│       ├── config/ version/ model/ store/ httpx/ middleware/
│       ├── api/<domain>/           auth/admin/chat/plugin/upload/site/user/migrate
│       ├── ws/                     hub(64 shards)/serve/dispatch/presence/outbox/agent/call (1:1 + group voice, records, connection details)
│       ├── sfutoken/ voicegw/      SFU room-token signing / voice credential gateway (short-lived TURN credentials)
│       ├── agentd/ agenttool/ mcp/ cluster/ bounded/
│       ├── plugin/ serverplugin/   user plugin + server plugin runtime
│       ├── service/ logx/ metrics/ router/
└── web/
    └── src/
        ├── core/network/ core/message/                              (kernel: transport primitives + envelope detection)
        ├── api/ lib/ optional/e2ee/ optional/agent/                 (API layer / app infrastructure / optional layer: dynamic import only)
        ├── features/ (chat / contacts / settings)
        ├── stores/ (auth/ws/conversations + indexing/drafts/members/friends/favorites/plugins/prefs/layout/site/e2ee/agents/badge/callLauncher/groupCall/videoAutoLoad)
        ├── composables/ (useWebSocket/usePluginHost/plugin/notifications/announcement/localCache/useOverlay/video*/call-window helpers)
        ├── components/ ui (18 Ui* + 2 settings helpers) / chat / common / call (CallOverlay/GroupCallOverlay/logic/quality/sfu) / declarative (22 components incl. markdown) / admin
        ├── types/proto.ts
        └── views/ (auth/settings/chat/legal/admin incl. call management)
```

---

## 5. Database Design (MySQL 8.0, utf8mb4)

### users
| Field | Notes |
|---|---|
| id | PK |
| username | unique, login name |
| password_hash | bcrypt |
| nickname | display name |
| avatar_color | default-avatar hue |
| email | nullable, unique |
| email_verified | bool |
| role | `user` / `admin` (first registrant becomes admin) |
| **token_version** | **JWT version; +1 on password change/ban/reset — old tokens die instantly** |
| banned_until / ban_reason | ban expiry (nullable) / reason |
| created_at / updated_at | |

### conversations (unified; direct & group isomorphic)
| Field | Notes |
|---|---|
| id | PK, the global `conv_id` |
| type | 1=direct 2=group 3=system announcement conversation (stores announcements only, not shown in the conversation list) |
| name | group name (empty for direct) |
| avatar | group avatar URL (the URL returned by the upload API; empty = default avatar) |
| mute_all | mute all members (owner / admins unaffected) |
| owner_id | group owner (empty for direct chats / the initial public group) |
| direct_key | direct-chat dedup key `smallID:largeID`, unique index `idx_conversations_direct_key` (migration 0024); `NULL` for groups and pre-existing direct chats |
| announcement / announcement_at / announcement_by | group announcement body (≤500 chars), publish time, publisher |
| created_at | |

### conversation_members
| Field | Notes |
|---|---|
| id | PK |
| conversation_id | |
| user_id | |
| role | `owner` / `admin` / `member` (both sides are `member` in direct chats) |
| mute_until | mute expiry (NULL = not muted; lapses automatically) |
| last_read_message_id | read up to (read receipts) |
| joined_at | |
| unique key | `(conversation_id, user_id)` |

> Direct: one `conversation(type=1)` + 2 member rows; group: `type=2` + N rows.
> Direct-chat idempotency: `EnsureSingle` looks up by `direct_key`, creates the conversation, adds members and initializes the inbox inside a transaction; on concurrent inserts the unique index lets only one through, and the loser rolls back and reuses the existing conversation. Pre-existing direct chats have `direct_key` as `NULL`, so historical data is unaffected.

### friends
`id, user_id, friend_id, status(0=pending 1=accepted 2=rejected), created_at`
> Unique index `uk_friends_pair (user_id, friend_id)` (migration 0025) means concurrent/duplicate requests no longer insert duplicate rows in the same direction; accepting upserts the reverse row, so mutual requests don't collide on the index.
> After acceptance both sides get a `status=1` row; an existing status=0/1 relation blocks duplicate requests (409); after rejection re-applying updates the original record.
> Deleting a friend: deletes both status=1 rows; existing direct conversations and history are preserved, only the friend relation is removed.

### messages
| Field | Notes |
|---|---|
| id | auto-increment (in-conversation cursor, guarantees order) |
| conversation_id | |
| sender_id | |
| client_msg_id | client-generated UUID, **server idempotency key**, unique index `(conversation_id, client_msg_id)`, guards duplicate sends on reconnect |
| msg_type | six built-in kinds: `text` / `image` / `audio` / `sticker` / `video` / `chatcard` (merged-forward card); anything else is a plugin-registered custom type (character whitelist validated) |
| content | column is `TEXT` (migration 0023); `text`: cap controlled by admin `chat.maxMessageLength` (max 5000 chars); `image` / `audio` / `sticker` / `video`: **the URL of a file uploaded to this site** (local is `/uploads/2026/11/xxx.png`, S3 is the `publicBase` absolute URL); before WS writes to the DB it validates that the URL falls under addresses recognized by `Storage.Owns()` — external links are forbidden |
| is_recalled | soft recall flag |
| recalled_at | recall time (server-written); the frontend shows "XXX recalled a message" accordingly and **removes that tip from the chat history after 3 minutes**. Recalled messages with NULL are treated as already expired |
| edited_at | edit time (server-written); NULL means never edited, the frontend shows "edited" accordingly, and offers the "Edit" entry only for the user's own **text messages within 5 minutes** |
| reply_to_id | quoted message id (**must belong to the same conversation**, validated before writing, to prevent quoting content from another conversation); NULL means a normal message. The brief is not persisted and is assembled in batch at query time |
| mentions | @-mentioned user ids (JSON array, groups only). Before writing it is filtered to "real members + deduplicated + excluding self + capped at 20" |
| forwarded | whether this is a forwarded message. Forwarding "copies content + msgType and sends a new message", does not reference the original, and later recall/deletion of the original does not affect it. Merged forwarding uses `msg_type=chatcard` with a compact snapshot JSON in `content` (`{v,title,items:[{n,t,m,c}]}`, max 20 items): truncated text, **media keeps its on-site URL**; tapping the card opens a detail drawer. The server checks sensitive words and media ownership inside the snapshot, search excludes cards (JSON keys would pollute the ngram index), and cards use a separate 12000-character limit |
| admin_deleted_at / admin_deleted_by | when and by whom an admin / group owner deleted a violating message; when non-NULL it is invisible to all members (the body is kept for audit) |
| created_at | DATETIME(3) |
| index | `(conversation_id, id)`, `sender_id` (migration 0021), FULLTEXT ngram `content` (migration 0022); `content` widened to `TEXT` in migration 0023 |

### user_conversations (inbox / conversation-list redundancy, performance-critical)
| Field | Notes |
|---|---|
| user_id | |
| conversation_id | |
| last_message_id / last_message_at | redundant, for ordering |
| unread_count | unread count |
| pinned | pin (**a personal setting**: my pin does not mean others pinned it) |
| muted | mute: only suppresses the red badge number (shown as a small dot on the frontend), unread still accumulates |
| archived | archive: collapsed out of the default list, viewable via the "Archived" filter |
| cleared_before_id | clear-history watermark: messages earlier than this id are no longer delivered to this user (the message bodies are kept) |
| mention_unread | there are unread @me messages: even when muted, "someone @mentioned me" is shown; cleared when a read is reported |
| unique key | `(user_id, conversation_id)` |

> The list query is `WHERE user_id=? ORDER BY pinned DESC, last_message_at DESC` — never scans the message table.
> On join/conversation creation this table is initialized: last_message_* synced to the conversation's latest message, unread_count=0, last_read_message_id = latest message id (no retroactive unread).
> Deleting a conversation = deleting this user's row; subsequent new messages recreate the row via `UpsertInbox`, so the conversation reappears.

### stickers (personal sticker library)
`id, user_id(index), url(255), created_at`; `(user_id, url)` unique, repeated favoriting is idempotent.
> Only URLs are stored; the files live in Storage. Deleting a sticker does not affect already-sent messages (messages store a URL snapshot).

### conversation_files (group file directory)
`id, conversation_id(index), uploader_id, name(120), url(255), size, created_at`
> The file bodies live in Storage; this table is just bookkeeping. The `name` snapshot is kept — storage uses random filenames that mean nothing to humans.
> Delete permission: the uploader or the group owner.

### invite_codes (registration invite codes)
`id, code(32, unique), created_by(index), max_uses, uses, expires_at(NULL=permanent), disabled, created_at`
> Codes are generated from **crypto/rand 12 bytes hex** (24 characters), never `math/rand` — an invite code is a credential and must be unpredictable.
> Redemption is done **atomically by a conditional UPDATE**: `UPDATE ... SET uses=uses+1 WHERE code=? AND disabled=0 AND uses<max_uses AND (expires_at IS NULL OR expires_at>NOW())`,
> all validity conditions live in the WHERE clause and are judged by the database, so concurrent registrations cannot oversubscribe the last slot.
> If registration fails midway (duplicate username etc.), `Refund` returns the slot; disabling only sets `disabled` without deleting, preserving the audit trail.

### login_attempts (login failure lockout)
`id, username(64, unique), failed_count, locked_until(NULL=not locked), updated_at`
> Counted by **username rather than uid**: failures are also counted when the user does not exist, closing the "username does not exist" bypass path (and the error copy stays identical, so it doesn't reveal whether an account exists).
> Failures increment atomically with `ON DUPLICATE KEY UPDATE failed_count = failed_count + 1`; on reaching the threshold `locked_until` is written and the count is reset;
> correct credentials delete the record; past the lock period it is cleaned up automatically. The threshold is configurable in the admin console, **0 = off**.

### plugins
| Field | Notes |
|---|---|
| id | PK |
| name / version / description | from the manifest |
| code_text | plugin code (stored server-side, ≤1MB) |
| permissions | JSON permission list |
| allowed_hosts | JSON, domains/paths allowed by the net permission |
| enabled | bool (user-level enable/disable) |
| **global_disabled** | bool, site admin global takedown (applies to all users, overrides enabled) |
| installed_by | |
| created_at | |

### admin_audits (site admin action audit)
`id, admin_id, action, target_type, target_id, target_name, detail, ip, created_at`
> Records every write action in the admin console (ban / unban / force logout / reset password / role change / plugin takedown and uninstall / announcement).
> `action` is a short enum string; `detail` holds readable information such as reason, days and affected rows; a write failure only logs a warning and does not block the main flow.

### email_codes (registration email verification codes)
`id, email(index), code_hash, purpose(register / change_email), attempts, expires_at(10 minutes), used_at, created_at`
> Only the **HMAC-SHA256 hash** is stored (key derived from `JWT_SECRET`), so even a database leak yields no usable code.
> Unique index `uk_email_codes_email_purpose (email, purpose)` (migration 0025): one row per email per purpose; sending a code row-locks and resets in place inside a transaction, preventing bypass of the 60-second cooldown.
> Five consecutive wrong attempts void the code automatically; successful verification consumes it (concurrent submissions of the same code succeed only once).

### password_resets
`id, user_id, token(unique, crypto/rand 64hex), expires_at(15 min), used(bool), created_at`

### message_deletions (delete for me)
`(user_id, message_id)` composite PK, created_at
> Affects only that user's queries and pagination; the message body is kept and other members still see it. The primary key makes repeated deletion idempotent.

### message_favorites (message favorites)
`(user_id, message_id)` composite PK, created_at; displayed newest favorite first.
> The favorites view JOINs messages and senders; recalled messages can still be favorited (the frontend renders by recall state).

### message_reactions (emoji reactions)
`(message_id, user_id)` composite PK plus emoji, created_at; each user has at most one emoji per message.
> History pagination aggregates them into `{emoji,count,mine}` and ships them with the messages; WS broadcasts increments only (set / remove).

### user_blocks (blocking)
`(blocker_id, blocked_id)` composite PK, created_at; a one-directional record, while the business layer treats any direction as "don't disturb each other".
> After blocking: no more messages can be sent in the direct chat and no new direct chat can be started; friend requests are intercepted in both directions.

### message_reports (message reports)
`id, reporter_id + message_id(unique), reason(≤200), status(0=pending/1=resolved/2=ignored), created_at`
> Each person can report a given message only once; admins deleting a violating message go through `messages.admin_deleted_*`, and the report record is kept.

### conversation_invites (group invite links)
`token(32 hex PK), conversation_id(index), created_by, expires_at(NULL=permanent), revoked, created_at`
> Any group member can generate one; group info can be viewed without logging in, but joining still requires login; validity 0–30 days (0=permanent).

### push_subscriptions (Web Push subscriptions)
`id, user_id(index), endpoint(500, unique), p256dh, auth, created_at`
> One row per browser endpoint; when a push returns 410/404 the row is deleted by endpoint. Skipped entirely when VAPID is not configured.

### system_settings (runtime configuration)
`key(PK,size:64), value(text), encrypted(bool), updated_by, updated_at`
> Key-value configuration written by admin "System Settings", **taking precedence over environment variables** (on startup the DB values override `Mailer` etc.).
> Only keys in the `store.IsKnownKey` whitelist are allowed: `mail.*` / `smtp.*` / `redis.*` / `storage.*` / `site.*` / `chat.*` / `upload.*` / `security.*`.
> Secret fields (`smtp.pass`, `mail.apiKey`, `mail.sesSecretKey`, `redis.pass`, `storage.secretKey`) are stored **AES-256-GCM encrypted**,
> with the key derived from `JWT_SECRET` (`store/secretbox.go`) — **changing `JWT_SECRET` makes these values undecryptable**.
> Public APIs never echo secret plaintext and only return `hasPass` / `hasSecretKey`; an empty value on submit means "do not modify".

### New tables and fields in migrations 0033–0052

| Migration | Table / field | Purpose |
|---|---|---|
| 0033 | `user_sessions` | login sessions (JWT `sid`, platform/client/version, IP, last seen, revocation) |
| 0035–0037 | `plugins` extension columns / server plugin tables | server plugins (JSON manifest / WASM), plugin distribution metadata |
| 0038 | `users.last_login_at` | last login time |
| 0039 | `ownership_transfers` | site-owner transfer requests and approval |
| 0040 | `users.sso_sub` | aggregated-login `sub` binding |
| 0041 | `message_outbox` | reliable message delivery queue (same-transaction write, `SKIP LOCKED`, lease, dead-letter `failed`) |
| 0042 | `e2ee_identities` / `e2ee_conv_keys` / `e2ee_protected_urls` + `conversations.e2ee_enabled` | E2EE identity keys & encrypted backup, wrapped conversation keys, GC protected URLs |
| 0043 | `agents` / `conversation_agents` / `agent_runs` / `agent_run_events` / `agent_audits` + `messages.sender_kind/sender_agent_*` | Agent runtime, bindings, streaming events and sender snapshots |
| 0044 | `agent_audits.prev_hash/hash` + `agent_audit_heads` | Agent audit hash chain |
| 0045 | `agent_approvals` | Agent write/external tool approvals |
| 0046 | `agent_workflows` | Agent cross-conversation scheduled workflows |
| 0047 | `e2ee_conv_secrets` + `conversations.e2ee_enabled` default | server-managed conversation keys (E2EE on by default) |
| 0048 | `users.password_hash` widened to `VARCHAR(255)` | holds ~97-char Argon2id PHC strings; a width of 60 truncates them into values that never verify |
| 0049 | `e2ee_conv_secrets.key_id` + `e2ee_conv_secret_versions` | versioned CK rotation: `enc2.` envelope carries keyId; old keys archived for decrypting history |
| 0050 | `call_quota` | monthly voice / video call quota (`(user_id, period)` PK, `used_seconds`) |
| 0051 | `call_quota.limit_minutes` | per-user voice monthly cap: 0 = site default, -1 = unlimited, positive = minutes |
| 0052 | `call_quota.video_used_seconds` | separate voice / video usage counters (`used_seconds` / `video_used_seconds`) |

Full definitions follow `server/migrations/` and `server/internal/model/`.

---

## 6. REST API (prefix `/api`)

Everything except register/login/forgot/reset/logout requires `Authorization: Bearer <token>`. Logging in also issues a same-origin `HttpOnly` cookie `mc_auth`, used only for browsers loading `/uploads` sub-resources and as a token-free fallback for the WS handshake; REST endpoints still accept only `Authorization`, avoiding any CSRF surface.

| Method | Path | Notes |
|---|---|---|
| POST | `/api/auth/register` `/api/auth/login` | returns `{token, user}` and issues the `mc_auth` cookie; when email verification is enabled, registration must carry `email` + `emailCode` |
| POST | `/api/auth/logout` | **no auth required**, clears the `mc_auth` cookie; does not revoke the JWT or kick WS (usable in maintenance mode) |
| POST | `/api/auth/email-code` `{email}` | sends a registration verification code (6 digits, 10 minutes, one-time); 60-second cooldown per email, and during the cooldown it still returns 200 with the remaining seconds |
| GET | `/api/me` | current user |
| POST | `/api/auth/forgot` `{email}` | sends a reset link (printed to log in dev) |
| POST | `/api/auth/reset` `{token, newPassword}` | sets new password (token_version+1) |
| PATCH | `/api/me` `{nickname?, email?, avatar?, avatarThumb?, emailCode?}` | edit profile; **changing the email requires a code sent to the new address**; avatar/avatarThumb accept png/jpeg/webp data URLs (server transcodes to the current Storage, DB keeps only URLs) or on-site upload URLs (`Owns` check), empty string clears; legacy data URLs still work |
| POST | `/api/me/email-code` `{email}` | sends an email-change code (to the new address) |
| POST | `/api/me/logout-others` | log out all devices: `token_version+1` invalidates every old JWT; simultaneously `KickUser` closes every established WS connection for that account (including the current device, which must log in again) |
| GET | `/api/users/search?kw=` | search people |
| GET | `/api/friends` `/api/friends/requests` | friends / incoming requests |
| POST | `/api/friends/apply` `{toUsername}` | send request |
| POST | `/api/friends/handle` `{requestId, accept}` | accept/reject |
| DELETE | `/api/friends/:friendId` | delete friend (both directions; direct conversations kept) |
| GET | `/api/conversations` | conversation list (last message, unread) |
| POST | `/api/conversations/single` `{toUserId}` | start/reuse direct chat |
| POST | `/api/conversations/group` `{name}` | create group (creator joins automatically) |
| GET | `/api/conversations/search?kw=` | search groups (public groups by fuzzy name match, returns id/name/member count) |
| GET | `/api/conversations/:id/messages?beforeId=&afterId=&limit=30` | history pagination (descending by `beforeId`); with `afterId` it switches to ascending incremental backfill (offline cap 200) |
| DELETE | `/api/conversations/:id/messages/:messageId` | delete for me: removed only from the current account's records, others still see it |
| GET | `/api/conversations/:id/members` | members |
| POST | `/api/conversations/:id/join` | join group |
| POST | `/api/conversations/:id/invite` `{userIds}` | pull your own friends into the group (up to 50; the whole batch is rejected if over the limit) |
| POST | `/api/conversations/:id/invite-link` `{expiresDays:0-30}` | generate a group invite link, returns `{token,path}` |
| GET | `/api/invite/:token` | **no login required** view of invited group info |
| POST | `/api/invite/:token/join` | join the group via the invite link |
| POST | `/api/conversations/:id/leave` | leave (owners cannot leave; transfer first) |
| POST | `/api/conversations/:id/read` `{upToId}` | report read (also clears "someone @mentioned me") |
| DELETE | `/api/conversations/:id` | remove from your own list (does not leave the group or delete messages) |
| POST | `/api/conversations/:id/clear` `{upToId?}` | clear my chat history (sets a personal watermark; message bodies are kept) |
| PATCH | `/api/conversations/:id/prefs` `{pinned?,muted?,archived?}` | personal conversation settings; omitted fields mean no change, only an explicit `false` cancels |
| PUT | `/api/conversations/:id/announcement` `{content}` | group announcement (owner only, ≤500 chars); an empty string revokes it; `conv_change` is pushed on change |
| GET | `/api/conversations/:id/files` | group file list (newest→oldest, ≤100); `[]` when empty |
| POST | `/api/conversations/:id/files` `{name,url,size}` | record a group file (the URL must belong to this site's storage) |
| DELETE | `/api/files/:id` | delete a group file (uploader or group owner) |
| GET/POST/DELETE | `/api/stickers` `/api/stickers/:id` | personal sticker library: list / favorite (idempotent) / delete; cap 200 |
| GET | `/api/site` | **no login required** public site info: `{name, allowRegister, maintenanceMode, maintenanceMessage, requireInviteCode, requireEmail, requireEmailVerify, maxMessageLength, recallMinutes, maxGroupMembers, maxImageMB, maxAudioMB, maxFileMB, maxVideoMB}`. Only publicly safe fields are exposed (`requireEmail/Verify` are the effective values); secret configuration is never in this API |
| PATCH | `/api/conversations/:id` `{name}` | owner renames |
| PUT | `/api/conversations/:id/avatar` `{avatar}` | group avatar (owner / admins; empty string restores the default) |
| POST | `/api/conversations/:id/kick` `{userId}` | owner / admins kick (cannot kick the owner or another admin) |
| POST | `/api/conversations/:id/admin` `{userId, admin}` | owner grants / revokes admin |
| POST | `/api/conversations/:id/mute` `{userId, minutes}` | mute / unmute (0–43200 minutes, 0=unmute) |
| POST | `/api/conversations/:id/mute-all` `{muted}` | mute all members (owner / admins can still speak) |
| POST | `/api/conversations/:id/transfer` `{userId}` | transfer ownership |
| GET | `/api/plugins` `/api/plugins/active` | my plugins / enabled list for boot |
| GET | `/api/plugins/:id/code` | serve plugin JS (own install & enabled; response `Content-Type: text/javascript`) |
| POST | `/api/upload?kind=image\|audio\|sticker\|file\|video` | multipart upload of images / audio / stickers / group files / video, rate-limited per user at 10/min. **Real type is decided by the file header** (HTML masquerading as .png is rejected; video falls back to container sniffing via `ftyp` brand / Matroska magic); image ≤8 MB, audio ≤5 MB, sticker ≤2 MB, group file ≤20 MB, video ≤30 MB (all configurable in the admin console); returns `{kind,size,url}` |
| GET | `/uploads/<year>/<month>/<random>.<ext>` | static serving of uploaded files (always mounted, compatible with historical URLs). **Login is required** (`Authorization` or the same-origin `mc_auth` cookie, `UploadAuth`); directory listing always 404; `Cache-Control: private, max-age=3600` + `nosniff`; non-admins cannot access in maintenance mode. With object storage, new files are served by S3/CDN and access control moves down to the bucket policy |
| GET | `/api/favorites?limit=100` | my favorites (newest favorite first); `[]` rather than `null` when empty |
| POST | `/api/messages/:messageId/favorite` | favorite a message (must be a conversation member), idempotent |
| DELETE | `/api/messages/:messageId/favorite` | remove from favorites |
| GET | `/api/search/messages?kw=&convId=&limit=` | message search: `convId` optional (present = within the conversation, omitted = global, searching only conversations the user has joined); ≥2 characters use FULLTEXT ngram phrase matching, single characters / index anomalies fall back to LIKE; excludes recalled / admin-deleted / self-deleted |
| GET/POST/DELETE | `/api/users/:id/block` | query / set / remove a block (one-directional record, intercepted in both directions at the business layer) |
| POST | `/api/messages/:messageId/report` `{reason}` | report a message (1–200 chars, once per person per message, repeats return `duplicate:true`) |
| POST | `/api/messages/:messageId/admin-delete` | admin / group owner deletes a violating message; broadcasts `message_admin_deleted`, each client removes it |
| GET | `/api/push/key` | Web Push public key and enabled flag `{enabled,key}` |
| POST | `/api/push/subscribe` | save subscription `{endpoint,p256dh,auth}` |
| DELETE | `/api/push/subscribe?endpoint=` | delete subscription |
| POST | `/api/plugins/upload` `/api/plugins/from-url` | upload / URL install |
| PATCH | `/api/plugins/:id` `{enabled}` | enable/disable |
| DELETE | `/api/plugins/:id` | uninstall |
| GET | `/api/admin/stats` | site admin: overview stats (users / conversations / messages / plugins / online count / uptime) |
| GET | `/api/admin/users?page=&kw=&role=&status=` | site admin: user list (filter by keyword / role / ban status) |
| GET | `/api/admin/users/:id` | site admin: user detail (including conversation, message and plugin counts and online status) |
| POST | `/api/admin/users/:id/kick` | site admin: force logout (without banning) |
| POST | `/api/admin/users/:id/ban` `{days, reason}` | ban (days=0 permanent), force logout |
| POST | `/api/admin/users/:id/unban` | unban |
| POST | `/api/admin/users/:id/reset-password` | reset password |
| GET | `/api/admin/plugins?page=` | site admin: plugins aggregated by name (installs/enabled/global state) |
| POST | `/api/admin/plugins/global-disable` `{name, disabled}` | global takedown / restore by plugin name (affects all users) |
| POST | `/api/admin/plugins/purge` `{name, userId?}` | force uninstall by plugin name (physical delete; omitting userId means all users) |
| POST | `/api/admin/users/:id/role` `{role}` | set / revoke site admin (at least one admin is kept) |
| POST | `/api/admin/announce` `{content}` | site-wide announcement: written into the system conversation (`type=3`) and pushed to all users |
| GET | `/api/admin/audits?page=` | site admin action audit (ban / kick / role / plugin / announcement) |
| GET | `/api/admin/invites` | site admin: invite code list (newest→oldest, with creator nickname) |
| POST | `/api/admin/invites` `{maxUses:1-1000, expiresDays:0-365, count:1-20}` | batch-generate invite codes (`expiresDays=0` permanent) |
| POST | `/api/admin/invites/:id/disable` `{disabled}` | disable / enable (no deletion, audit trail kept) |
| GET/PUT | `/api/admin/settings` | system settings (mail transport smtp/api/ses / Redis / object storage / site / chat rules / upload caps / login security / sensitive words / storage quota). Secrets only return `hasXxx`, empty means no change; out-of-range numbers return 400 rather than silently clamping |
| POST | `/api/admin/settings/smtp/test` `{to}` | send a test mail over the current transport; failure returns a generic Chinese error with details only in the server log (no credential leakage) |
| GET | `/api/admin/storage/stats` | local attachment usage (file count / bytes / orphan count) |
| POST | `/api/admin/storage/gc` `{dryRun}` | clean up orphan files not referenced by messages / stickers / group files / avatars |
| GET/POST | `/api/admin/backups` | backup file list / back up now (requires `mysqldump`) |
| GET | `/api/admin/update/status` | online-update status snapshot (polling) |
| GET | `/api/admin/update/check` | check the latest version (release build Release / source build `origin/main`) |
| POST | `/api/admin/update/start` | trigger an update (systemd deployments only; disabled by `WEB_UPDATE=false`) |
| GET | `/api/health` | health probe (no auth) |
| GET | `/api/version` | current build `{version, commit, buildTime}` (no auth) |
| GET | `/api/metrics` | Prometheus metrics (requires Bearer when `METRICS_TOKEN` is non-empty) |

Conventions: errors `{error:"msg"}`; group admin checks the `owner` / `admin` roles; `/api/admin/*` checks `role=admin`.
`PATCH /api/me` changing the email must consume a code sent to the new address; only after success is it written and `email_verified=true` set; unbinding (empty string) needs no verification.
Plugin upload / URL install hitting "same user + same name" performs an **upgrade overwrite** (reuses the record, keeps enable state, response header `X-Plugin-Updated: true`); when the upgraded `permissions` / `allowedHosts` set differs, the response also carries `X-Plugin-Perms-Changed: true` (the frontend forces re-confirmation; declining disables the plugin), and installs and upgrades are written to the audit table (`plugin_install` / `plugin_update`).

> **Additional endpoints**: the table above is an early core view; authoritative endpoint lists are in [Backend Spec §3.2](后端需求规格.md) and `server/internal/router/router.go`. Later additions include 2FA / SSO / QR login / login sessions (`/api/auth/*`, `/api/me/2fa/*`, `/api/me/sessions`), `GET /api/client/version`, `/api/call/config`, E2EE (`/api/e2ee/*`, 7 endpoints), Agent management / conversation binding / run replay (`/api/agents/*`, `/api/conversations/:id/agents`, `/agent-runs`), Agent workflows (`/api/agent-workflows*`) and admin dead-letter outbox (`GET /api/admin/outbox/failed`, `POST /api/admin/outbox/:id/replay`). RESTful resource endpoints and deprecated compatibility endpoints are listed in [RESTful规范.md](../backend/RESTful规范.md).

---

## 7. WebSocket Protocol

Connection: `GET /ws?token=<JWT>`; when the token is missing it falls back to the same-origin `mc_auth` cookie (a newer approach that keeps tokens out of access logs; the current frontend still uses query). The handshake validates login state, `token_version`, ban status and maintenance mode; 25s heartbeat (plus a protocol-level ping fallback on the server).
The handshake also validates an **Origin whitelist** (`FRONTEND_URL` config, anti cross-site WebSocket hijacking; non-browser clients without Origin pass but still need a token).
**Every frame** re-checks ban status and `token_version` before routing (`Dispatch` → `checkConnState`); on failure it replies with an `error` frame and disconnects — no longer "checked only on the chat frame". All uplink frames are also checked for "is this user a member of the conversation"; non-members are dropped with an `error` frame.
`?token=` still ends up in reverse-proxy / application access logs, so `/ws` access logging should be disabled or redacted in deployment; the frontend can later migrate to a token-free cookie handshake (requiring same-origin deployment). See [安全与迁移指南.md](安全与迁移指南.md) §3.

### Uplink
```ts
type ClientFrame =
  | { type:"chat"; convId:number; clientMsgId:string; content:string; msgType?:string /* defaults to text; for image/audio/sticker/video the content must be a URL uploaded to this site; chatcard content is snapshot JSON (≤12000 chars) */;
      replyToId?:number; mentions?:number[]; forwarded?:boolean }
  | { type:"typing"; convId:number }
  | { type:"read"; convId:number; upToId:number }
  | { type:"delivered"; messageId:number } /* direct-chat delivery receipt: the receiver confirms and it is relayed to the sender */
  | { type:"recall"; messageId:number }
  | { type:"edit"; messageId:number; content:string } /* own messages only, within 5 minutes, unrecalled text messages */
  | { type:"reaction"; messageId:number; emoji:string; action:"set"|"remove" }
  | { type:"ping" };
```

### Downlink
```ts
type ServerFrame =
  | { type:"message"; id:number; convId:number;
      from:{id:number;nickname:string}; content:string;
      msgType:string; /* text | image | audio | sticker | video | chatcard | plugin-defined */ clientMsgId?:string;
      replyToId?:number; replyTo?:ReplyBrief; mentions?:number[]; forwarded?:boolean; createdAt:string }
  | { type:"message_update"; id:number; convId:number; content:string; editedAt:string /* RFC3339, server time */ }
  | { type:"recall"; messageId:number; convId:number; recalledAt:string /* RFC3339, server time */ }
  | { type:"reaction"; messageId:number; convId:number; emoji:string; before?:string; userId:number; action:"set"|"remove" }
  | { type:"message_delivered"; messageId:number; convId:number; userId:number }
  | { type:"message_admin_deleted"; messageId:number; convId:number }
  | { type:"read"; convId:number; userId:number; upToId:number }
  | { type:"typing"; convId:number; userId:number }
  | { type:"presence"; userId:number; online:boolean }
  | { type:"user_change"; userId:number; nickname:string; avatar:string; avatarColor:string }
  | { type:"conv_change"; convId:number; meta?:boolean /* true=members/group name/announcement changed */ }
  | { type:"kicked"; reason:string }
  | { type:"pong" } | { type:"error"; reason:string };
```

**Idempotency**: uplink `chat` carries `clientMsgId`; the server dedupes by unique index; the frontend dedupes by message `id` (by `clientMsgId` before echo), so reconnects never duplicate sends or receives.
**Uplink frame cap**: 64 KB (`maxMsgSize` in `ws/serve.go`). This must cover the byte length in UTF-8 of the `chat.maxMessageLength` cap of 5000 chars (about 20 KB) plus JSON overhead; the former 4 KB would disconnect legitimate long messages once an admin raised the length.

---

## 8. Plugin System (Option A: Declarative UI)

### 8.1 Runtime model
- Each plugin = one file (≤1MB), code served by the backend, injected by the frontend via **`srcdoc` into a sandbox iframe** (`sandbox="allow-scripts"`, without `allow-same-origin`), no cross-origin loading needed. Without `allow-same-origin` the parent page has no right to touch the iframe document, and `document.open/write` throws `SecurityError`, so a blob URL + `document.write` cannot be used.
- Plugins **never touch the DOM or the host window**; they run logic in the sandbox and talk to the host bridge via `postMessage`; the iframe is an opaque origin (`Origin: null`) with no access to the host's localStorage / cookie / JWT.
- **Language**: both JavaScript and TypeScript. When uploading a `.ts` (`?lang=ts`) or installing a URL ending in `.ts`, the server transpiles file by file to ES2020 JS with an embedded **esbuild** before storing; the frontend sandbox does no compilation, so neither plugin size nor the initial bundle is affected. The manifest is always parsed from the **source**; if transpilation drops comments, they are restored.
- See [`插件开发.md`](插件开发.md) for the development guide.

### 8.2 Declarative UI protocol
When a plugin wants to show UI, it sends a **UI description JSON** to the host, which renders it with whitelist components only:

```json
{
  "kind": "panel",
  "title": "Weather",
  "body": [
    { "component": "text", "props": { "content": "Hangzhou Sunny 22°C" } },
    { "component": "button", "props": { "text": "Refresh" }, "action": "refresh" }
  ]
}
```

**Whitelist components (22 total)**: `text / image / button / input / select / textarea / checkbox / switch / segmented / card / list / divider / link / table / progress / badge / tabs / steps / empty / loading / upload / markdown` (`select` / form controls / `tabs` / `steps` / `empty` / `loading` / `upload` were added in SDK v5; `markdown` is rendered by the host-side safe parser).
- Components outside the whitelist, `javascript:` links and inline scripts are always rejected.
- Custom message types work the same way: `api.registerMessageRenderer("weather", payload => UI description)`; the host renders inside the message bubble.

### 8.3 Plugin SDK
| API | Purpose | Permission |
|---|---|---|
| `api.on(event, fn)` | listen to `message:new / message:recall / conv:open / presence / ui:action / message:action` | `message:read` |
| `api.send(convId, payload, msgType?)` | send messages (custom types allowed) | `message:send` |
| `api.registerMessageRenderer(type, fn)` | custom message type → UI description | `message:render` |
| `api.addSidePanel(desc)` | send side-panel UI description | `ui:panel` |
| `api.registerMessageAction({id,label})` | message context-menu item: clicking it delivers `message:action` (only to the registrant) | `ui:actions` |
| `api.me()` / `api.conv.current()` / `api.conv.members()` / `api.messages.recent(n)` | read-only context: own identity, conversation overview, members, briefs of the latest n messages | `conv:read` |
| `api.nav.openConversation(id)` / `api.nav.jumpToMessage(id)` / `api.toast(text, kind?)` | host-side actions: switch conversation, locate a message, light toast | `ui:host` |
| `api.storage.get/set` | per-plugin namespaced storage | `storage` |
| `api.request(url, opts)` | **client-side bridged execution**: the host validates against `allowed_hosts` then forwards via fetch; natural CORS constraints, the server never egresses | `net` |
| `api.theme.apply(cssVars)` | change theme | `ui:theme` |

### 8.4 Security
- The sandbox injects a bootstrap script via `iframe.srcdoc`; CSP is `default-src 'none'`, only `script-src/style-src 'unsafe-inline'`, `img-src data:`, `connect-src` narrowed to the manifest's `allowedHosts` (`'none'` when undeclared), and `base-uri/form-action/frame-src/object-src/worker-src` disabled. `</script` and `<script` are escaped before injection to prevent prematurely closing the bootstrap script.
- The bridge enforces the manifest permissions + `allowed_hosts` double whitelist; plugins **cannot get the JWT**, cannot read host storage, cannot touch other plugins.
- **Events are filtered by permission**: `message:new` / `message:recall` / `presence` are only delivered to plugins declaring `message:read`; when a plugin lacks `message:read`, the `ui:actions` callback receives message metadata only, without the body.
- **Raw `fetch` no longer works**: the opaque origin plus CSP `connect-src` prevent plugins from issuing requests of their own, so they must use `mc.request` instead. The SDK object injected by the host is named `api`, so plugin code calls `api.request(url, opts)` (typed as `McApi`); `mc.request` refers to this same method. It is still constrained by both `allowed_hosts` and the target site's CORS.
- Install shows the permission list; installed only after confirmation; the site admin can globally take down a plugin by name in the admin console (`plugins.global_disabled=1`, all users stop it immediately).
- **Upgrade**: installing the same name again as the same user upgrades the version in place — reuses the record (same id), keeps enable/takedown state, updates code & permissions; enabled plugins reload the new code immediately after frontend confirmation.
- Plugin network requests all execute browser-side through the host bridge (§8.3); the server never egresses and there is no plugin-side SSRF surface; SSRF protection only guards URL install.
- **URL install SSRF protection**: before fetching, the server resolves the host IP and rejects private/reserved/loopback addresses and non-http(s) schemes, with response-size and timeout limits.

---

## 9. Backend Core: Send Pipeline, Performance & Scaling

### 9.1 Send pipeline
1. Validate conversation membership, ban status and rate limit. The member row and the conversation attributes (system channel / mute-all / direct chat) come from **one `conversation_members JOIN conversations`** (`MemberWithConversation`) instead of a `MemberOf` + `ByID` pair of point lookups; chat / edit / delivered share the same `memberForFrame`. `client_msg_id` idempotency is enforced by the unique index: a normal new message goes straight into the write transaction, and the stored message is re-read/replayed only when the insert actually hits a duplicate key (concurrent resend or reconnect retry), avoiding an ineffective SELECT on every successful send.
2. In one transaction write `messages` (get id), batch-upsert members' `user_conversations` (last_message; `unread_count+1` for non-senders), and insert one `message_outbox` event.
3. A background outbox worker consumes the event: fan-out `message` frames, push `conv_change` to other receivers, send offline Web Push, and emit the `message:new` plugin event.
4. When a read is reported on an open conversation: clear `unread_count`, write `last_read_message_id`, push `read` frames to other online members.

> Reliable delivery: `message_outbox` commits with the message, so a crash cannot leave "stored but never broadcast". The worker claims with `SKIP LOCKED`, retries with exponential backoff and reclaims processing events after a 2-minute lease; reclaiming an expired lease counts as a failed attempt (`attempts+1`, moving to the `failed` dead-letter list at the limit) so a worker that crashes right after claiming cannot keep attempts frozen. After commit the worker is woken without blocking (the 2s poll is only a safety net), so receivers no longer wait for a fixed poll interval. Delivery is **at-least-once**; the client dedupes by message id / clientMsgId. Inbox `last_message` and the unread bump share one `ON DUPLICATE KEY UPDATE`, so a group message no longer locks the same `user_conversations` rows twice.

> Recall: only by the sender, within the `chat.recallMinutes` limit (default 2 minutes, 0=off); if a receiver hasn't read it yet (their `last_read_message_id < recalled id`), their `unread_count` decrements by one accordingly.

### 9.2 Performance
- **Outbox decouples fan-out**: the sender readPump only validates and commits; the worker consumes same-conversation events in order, so a large group fan-out no longer blocks the sender's next frame.
- The Hub shards by **userID** into 64 locks (`shards[uid%64]`); broadcast only locks the target shard; multi-device per user (`userID->[]*Client`) with reference-counted offline. Sharding by user keeps one user's devices in the same shard so each delivery locks one shard; sharding by conversation would require locking the multiple shards its members live on per fan-out.
- **Queries do not materialize irrelevant rows**: the conversation list only takes "member count (one `GROUP BY`) + the direct-chat peer" and no longer JOINs all members of all the user's conversations back to `users` (20 full groups drop from ~4000 rows to a few dozen); group search likewise replaces "N hits → N COUNT queries" with one `GROUP BY`.
- **One file per image**: the browser compresses to max edge 1600 / webp q0.82 before upload, and the server no longer derives thumbnails. An earlier version generated a ≤480px `_t.jpg` to save bubble traffic, but the trade-off did not pay off (a 76 KB image produced a 50 KB thumbnail — 26 KB saved for one extra object, one extra write and a doubled storage listing), so only the main image is stored and the bubble / lightbox / save / download all use it. Legacy `_t.jpg` files are reclaimed by orphan cleanup.
- **Message search uses FULLTEXT**: `messages.content` gets an ngram full-text index (migration `0022`; AutoMigrate does not create full-text indexes, so `EnsureMessageFulltext` idempotently adds it at startup based on information_schema). ≥2-character keywords use `MATCH...AGAINST` phrase mode to approximate LIKE substring semantics (a quoted phrase guarantees contiguity); single characters (the ngram minimum token is 2) and index anomalies fall back to LIKE.
- **Don't COUNT when a boolean will do**: `/api/site` is polled by every online client every 30 seconds, so "does any account exist" uses `SELECT 1 ... LIMIT 1`, sparing InnoDB a full traversal of the smallest index's entries.
- **Cache parsed config**: `Ops()` is called at least twice per request (maintenance middleware + handler), so the parsed result is cached in an `atomic.Pointer` and cleared on `Save/Invalidate`; otherwise every request would deep-copy the config map and parse ~20 keys.
- **Auth avoids large columns**: REST Auth uses `ByIDNoAvatar()` (omits only the 256KB avatar MEDIUMTEXT but **keeps** password_hash / 2FA columns, so `Save(me)` cannot blank the hash and 2FA password re-auth still works); `GET /me` and `UpdateMe`, which need the avatar, fetch the full row separately. `/uploads` media auth and WS state rechecks use the even smaller `ByIDBasic()`.
- **Short-TTL caches with immediate invalidation**: conversation member lists (30s, `ws/membercache.go`) and presence / user_change audiences (20s, `ws/presence.go`) use short TTLs; REST-side member add/remove and friend accept/delete invalidate them immediately via `InvalidateMembers` / `InvalidateRelated`, so the TTL only covers unwired direct-DB changes. Both caches are swept every 5 minutes by `Hub.Run` so memory does not grow monotonically on long-running sites.
- **Coalesce connection-state checks per login session**: `checkConnState` caches results for 5 seconds by `uid + sid + token_version`, with same-key singleflight coalescing misses at expiry. Eight tabs in one account used to issue eight identical user + session JOINs per cycle; now they share at most one. `checkedAt` records the real query time, so a cache hit cannot stretch the fallback window to nearly 10 seconds. At 10k connections with 8 connections per account, recheck queries drop from ~2000 QPS to 250 QPS (-87.5%). Expired keys are swept by the 45-second connection audit.
- **One member-list read per send**: direct-chat block checks, @ mention filtering and inbox fan-out share the ids returned by `MemberUserIDsCached`; the direct-chat peer is found in memory instead of issuing a separate `OtherMemberID` query. Together with the "member + conversation attributes in one JOIN" change above, a successful direct message saves 3 database round trips and a group message 2 compared with the original path; `delivered` (fired per message per reader) drops from 2 point lookups to 1.
- **Auth does not reflect**: for tokens with the canonical HS256 header, `middleware.ParseToken` takes a hand-written fast path (byte-exact header compare → base64 decode → constant-time `hmac.Equal` → one structured JSON decode) and falls back to the generic `golang-jwt` parser only for non-canonical headers. `/uploads` media auth and REST Auth run on every request: 8.2µs / 2824B / 59 allocs → 4.0µs / 1600B / 17 allocs (≈2.1x). It also accepts HS256 only, which removes any room for `alg` confusion.
- **Lock-free reads in the rate-limit table**: `LimiterStore` now uses `sync.Map` plus per-entry atomic timestamps, so the read path (hitting an existing bucket) takes no global lock; only "create the first bucket" and "bounded eviction" hold `insertMu`. Previously every rate-limit call site shared one `sync.Mutex`, which got slower as the table and concurrency grew; with 256 keys in parallel: 1 core 101 → 115ns (slightly worse), 8 cores 190 → 29ns and still falling with more cores (≈6.5x).
- **Index completion**: `messages(sender_id)` (admin stats by sender, migration `0021`), `messages(conversation_id)` (cursor pagination; an InnoDB secondary index leaf contains the PK, equivalent to `(conversation_id, id)`), `(conversation_id, client_msg_id)` unique (idempotency), `friends (friend_id, status)` (friend reverse lookups / presence, migration `0031`).
- Per-connection send channel (256) + write timeout; slow consumers are kicked; read/write pumps separated.
- **Group cap 200 members** (bounds fan-out write amplification and single-shard hotspots); mega-groups move to a "pull model" in v2 (no write fan-out).
- History uses cursor pagination (`beforeId`), OFFSET deep paging forbidden.
- Compression: REST uses `gin-contrib/gzip` (excluding `/ws`, responses <1KB not compressed); WS enables `permessage-deflate` (`EnableCompression` in `upgraderFor`, can be disabled under connection pressure); frontend build outputs gzip/brotli.

### 9.3 Rate limiting & account protection
- Login/register/forgot: 10/min per IP.
- Sending messages: 20/min per user.
- Plugin upload/URL install: 5/min per user.
- Media upload (image / audio / sticker / video / group file): 10/min per user (prevents use as an image host).
- **Login failure lockout** (`login_attempts` table, threshold and duration configurable in the admin console, 0 = off): failures accumulate per account,
  and on reaching the threshold the account is temporarily locked (429 + remaining minutes), auto-cleaned once the lock period passes. Counted by username rather than uid —
  failures are also counted when the user does not exist, closing the "username does not exist" bypass; correct credentials reset the count;
  **a failed count increment only logs and never returns 500**, otherwise it would hand attackers a way to cripple the login endpoint. Complementary to IP rate limiting.

### 9.4 File storage (local ↔ object storage)

Images / audio / video in messages store **URLs only**; where they actually live is decided by the `service.Storage` interface — swapping the storage implementation requires no data change. The on-disk extension for video is decided by container sniffing (mp4 / webm / mov / m4v), and the object storage `Content-Type` is given by kind + extension (`.webm` must distinguish `audio/webm` from `video/webm`, otherwise video is handled as audio). Uploads are **streamed** (`FileStreamSaver`): multipart parts are read and written to a temp file as they arrive, renamed atomically for local storage and uploaded to S3 with a known length — files never sit in memory whole; local quota checks use a 60s TTL cache plus incremental accumulation on success.

| Implementation | Trigger condition | URL shape | Static serving |
|---|---|---|---|
| `LocalStorage` | admin has not configured `storage.endpoint` + `storage.bucket` | `/uploads/2026/11/<128bit>.png` | backend `GET /uploads/**` (authenticated + `private, max-age=3600` + directory listing disabled) |
| `S3Storage` | the above two configured in the admin console (MinIO / AWS S3 / OSS / COS, minio-go) | `<publicBase>/2026/11/<128bit>.png` | served by object storage / CDN |

**Key constraints**:

1. **Type is decided by the file header, never the extension**. `http.DetectContentType` reads the magic bytes; containers such as webm/m4a that return `application/octet-stream` get a second recognition pass on their signature. Renaming HTML to `.png` is rejected (otherwise, combined with browser MIME sniffing, it could become stored XSS).
2. **Filenames are 128-bit random**, non-enumerable; directories are sharded by `year/month` to avoid too many files in one directory.
3. **URL ownership is validated before WS writes to the DB**: the content of `image` / `audio` must be an address recognized by `Storage.Owns()`, preventing users from injecting `https://evil.com/x.png` (the message would look normal but the receiver would load an external resource → IP leak, trackable pixel stats).
4. **Incomplete S3 config falls back to local; a complete config never silently falls back**: with bucket set but endpoint/keys missing, local storage is used so uploads remain available; once complete, init/upload failures return errors instead of causing a data split.
5. **Switching storage does not migrate historical files**: `/uploads/...` in old messages is still served by the local static service (the local implementation stays); new messages use the new storage.
6. **In S3 mode `/uploads` auth does not apply**: new files are `publicBase` absolute URLs whose access control belongs to the bucket policy/CDN; the local static service only covers historical files. Attachment GC also only scans local `DATA_DIR/uploads`; S3 orphan objects need a separate lifecycle rule.

### 9.5 Scaling boundary (explicit, not vague)
- **This phase is single-instance**: presence, Hub routing and message outbox consumption all live in memory; extra replicas drop messages for users connected elsewhere, so no horizontal scaling.
- Multi-instance in v2 requires: stateless Go + Redis (presence, connection routing, cross-instance pub/sub); the Hub would need a rewrite — not in this phase.

### 9.6 Operational switches (`store.Ops`, all take effect immediately)

The operational parameters in the admin "System Settings" and infrastructure configuration such as Redis / storage ("needs a restart") are two different classes (mail transports smtp/api/ses take effect immediately and belong to the former):
the former reads `store.SettingStore.Ops()` — typed reads with defaults and range clamping; after `Save` invalidates the cache, the next request sees the new value.

| Group | Setting | Wiring point |
|---|---|---|
| Site | `site.name` | browser title, login-page brand name (delivered by `GET /api/site`) |
| Site | `site.allowRegister` | register endpoint 403 + login page hides the register entry |
| Site | `site.maintenanceMode` / `maintenanceMessage` | see below |
| Site | `site.requireInviteCode` | registration must carry a valid invite code (atomic redemption, refunded on failure) |
| Chat | `chat.maxMessageLength` (100–5000) | WS length validation + frontend input `maxlength` / character counter |
| Chat | `chat.recallMinutes` (0–60, **0 = recall off**) | WS recall validation + frontend context menu |
| Chat | `chat.maxGroupMembers` (2–2000) | join transaction validation (holds even under concurrency) |
| Upload | `upload.maxImageMB / maxAudioMB / maxFileMB / maxVideoMB` (1–32 / 1–32 / 1–200 / 1–100) | the upload handler caps via `MaxBytesReader` using the current value; `storage.Save` gains a `maxBytes` parameter (size is a caller policy, not hard-wired in the storage layer) |
| Security | `security.loginMaxAttempts` (0 or 2–20) / `loginLockMinutes` (1–1440) | login failure lockout (see §9.3) |

**Maintenance mode** (`middleware.Maintenance`):

- Attached to the `authed` route group (after Auth, so the role is readable) and to `register / forgot / reset`; admins pass, everyone else gets **503 + `{maintenance:true, message}`**.
- Whitelisted (no middleware): `/api/site` (the frontend needs the maintenance copy), `/api/health`, `/api/version`, **`/api/auth/login` (must stay available so admins can log in)**.
- `ws.Serve` gains a settings parameter: during maintenance a non-admin handshake gets 503 directly — blocking REST while established connections can still send/receive would be no block at all.
- Frontend: `stores/site.ts` refreshes the config every 30 seconds, and the App layer renders `MaintenanceView` when "maintenance && not admin && not on /login"; the maintenance page has an "admin login" entry to close the loop.
- Admins can still reach `/api/admin/*` (that group does not go through the `authed` middleware chain), so they can get into the admin console and turn maintenance off.

**Defaults equal pre-change behavior**: `OpsFrom()` falls back to defaults for missing / dirty values, so a bad value in the DB never wedges a feature;
saving in the admin console validates ranges explicitly (out of range 400) without silent clamping — an admin entering 50000 and getting 5000 quietly would think the save failed.

---

## 10. Deployment

- Frontend `npm run build` → static files served by Nginx; Nginx reverse-proxies `/api` to `:8080`, `/ws` with `Upgrade`/`Connection` headers (examples: `deploy/nginx.conf.example` bare-metal / `deploy/nginx.compose.conf` containers).
- **HTTP/2 / HTTP/3**: TLS terminates at nginx; browsers get HTTP/2 (`http2 on`) and HTTP/3 (`listen 443 quic` + `Alt-Svc: h3`), while the upstream hop and `/ws` stay on HTTP/1.1 (WebSocket does not run over h2/h3). QUIC requires nginx ≥ 1.26, TLS 1.3 and UDP 443 — see ops guide §3.4.
- Local one-command environment: `docker-compose.yml` (MySQL 8 + backend, first start runs `MIGRATE=true` to create tables).
- Production creates tables with versioned SQL from `migrations/`, not AutoMigrate.
- Production must set `JWT_SECRET` (release mode refuses to start without it) and `FRONTEND_URL` (WS Origin whitelist + password-recovery links).
- **Install (release-build mode, recommended)**: `scripts/package-release.sh` tags on the build machine and produces a precompiled package (ldflags injects the version; contains the backend binary + frontend dist + migration SQL), uploaded as a GitHub Release attachment; on the server `scripts/install.sh` downloads and deploys with one command (auto-detects architecture/distro, sha256 verification), **no Go / Node / git needed — the server compiles nothing** (details in Ops Manual §3.1).
- **Upgrades**: three equivalent paths — ① `scripts/update.sh` (source deployment, blue-green two-instance hot swap); ② the `scripts/update.sh` inside the release package (release deployment, download a new Release, replace and restart gracefully); ③ the site admin console's "Online Update" tab (`server/internal/service/updater.go`: checks the GitHub Release for the selected channel — Stable `/releases/latest` or Beta prerelease from the release list — against `/api/version` → downloads and verifies → atomic replace → systemd restart; the old source-build mode has been removed). Security boundary: only the site admin can trigger it (Admin middleware + audit), the URL and commands are all fixed (version numbers come from the Release server, with no user input accepted), and `WEB_UPDATE=false` disables it entirely. This endpoint is essentially "an admin account can trigger a code update", so a leaked account equals server control — the early design omitted in-app upgrade to avoid that risk and later added it at the user's request, with the risk narrowed by the boundary above.
- **Automatic updates** (`server/internal/service/autoupdate.go`): on systemd-managed deployments controlled by `AUTO_UPDATE` (**default off** `false`). Every `AUTO_UPDATE_INTERVAL` minutes (default 30) it checks GitHub Releases on the selected update channel (Stable / Beta prerelease) and, on a new version, reuses `Updater.Start()` — the same path as the admin console (download → verify → replace → restart) — writing an `auto_update` audit entry each time. The site owner can also toggle it in the admin console's Online Update tab with the current password (`PUT/DELETE /api/admin/update/auto`, persisted in `DATA_DIR/logs/update-auto`; channel persisted in `DATA_DIR/logs/update-channel`; both survive restarts). Docker / bare-metal deployments without systemd do not auto-update; `WEB_UPDATE=false` disables it as well. Runtime state is returned in the `auto` field of `/api/admin/update/status`.
- Config (DB DSN, JWT_SECRET, mail transport credentials) goes through environment variables, never committed.

## 11. Local Run
```bash
# Backend (either)
docker compose up -d --build        # one command: MySQL 8 + backend :8080
# or manually: cd server && cp .env.example .env && go run ./cmd/server

# Frontend
cd web && npm install && npm run dev  # :5173, /api and /ws proxied to :8080
```
The first registered account becomes the site admin (`/admin`: ban users / reset passwords / global plugin takedown).

## 12. Delivery & Git Conventions
- Remote: GitHub `https://github.com/modern-day-team/modern-chat-new.git`, branch `main`.
- `main` is protected: branch from the latest `main`, then automatically commit → push the branch → open a PR to `main` after each module. Merge only after CI is green and the user has reviewed; never push directly to `main`, and AI never merges on its own.
- **Docs and code update together**: users do not read commit logs, and docs are the only window into feature changes. Whenever a commit involves a content update (new feature, behavior change, entry-point move, config addition/removal, deployment change, etc.), the change must be written into the corresponding doc **in the same commit**, never deferred or backfilled:
  - Feature/architecture/protocol changes → `docs/architecture/设计文档.md` (and §13 implementation log when necessary)
  - API field/validation/error-code changes → `docs/backend/后端需求规格.md` (change the doc before the code)
  - Frontend structure/interaction/information-architecture changes → `docs/frontend/前端技术方案.md`
  - Environment variable/deployment/ops changes → `docs/ops/运维手册.md`
  - User-visible feature increments → `CHANGELOG.md` (the `[Unreleased]` section)
- `.gitignore` ignores `node_modules/`, `dist/`, `.env`, build artifacts, logs.
- Full rules: [Git开发与提交规范.md](Git开发与提交规范.md) — branches, commit messages, pre-commit checks, don'ts, component collaboration and AI conventions.

## 13. Review Conclusions & Implementation Log

### 13.1 v3 review additions (2026-10-24)
Group search/leave/delete-friend APIs (§6), `client_msg_id` unique-key scope (§5), join initialization (§5), recall unread rollback (§9), plugin global takedown field (§5/§8), `api.request` client-bridged execution (§8), direct-chat concurrency race accepted (§5), WS frame membership check (§7).

### 13.2 Implementation complete (2026-10-24)
- **Frontend `web/`**: auth (login/register/recovery), four-column chat (icon rail / group filter pane / conversation & contact list / chat area + detail panel), grouped consecutive messages with read/recall folding, add-friend dialog (username/nickname search, inline accept), group admin, plugin sandbox host + declarative renderers, plugin management drawer, admin console (users + plugins), responsive (tablet folds detail / phone single panel), design polish (contrast, tabular numerals, focus reachability).
- **Backend `server/`**: all §6 APIs, §7 WS protocol (64-shard Hub / read-write pumps / presence / kicked), plugins (manifest validation / SSRF / upgrade overwrite / global takedown), admin console, three rate-limit tiers, structured logs, graceful shutdown, `migrations/0001…0032`.
- **Tests**: `go build` / `go vet` / `gofmt` / unit tests / integration tests (real MySQL full chain: auth→friends→direct→WS send/receive→idempotency→read→recall→unread→groups→ban kick→plugin install/upgrade/SSRF/takedown) all green; frontend `vue-tsc` / `oxlint+eslint` / `vite build` all green.
- **Security hardening** (after code review): WS Origin whitelist, `JWT_SECRET` enforced in production, configurable recovery-link base + constant-time compare, certificate files gitignored.
- **Delivery assets**: `docker-compose.yml`, `server/Dockerfile`, dual nginx configs, example plugins, `scripts/install.sh` / `package-release.sh` / `update.sh` / `uninstall.sh`, `/api/version` version verification.

### 13.3 Deviations from the initial design (adjusted during implementation, written back into this doc)
- The send pipeline & presence live in `internal/ws` (coupled with the Hub to avoid a ws ↔ service dependency cycle); `internal/service` carries the mailer / storage / push / backup / updater.
- Added `internal/version` (build version injection), the admin plugin aggregation API, same-name plugin upgrade semantics, `/api/health` and `/api/version`.
- The spec document `后端需求规格.md` unified `before_id` / `new_password` to camelCase (`beforeId` / `newPassword`), matching the frontend.
- Hub shards by **userID** rather than the `conversation_id` written in §9.2 of this doc (`shards[uid%64]`): broadcasting is essentially "deliver by user", and sharding by user keeps one user's devices in the same shard so each delivery locks one shard; sharding by conversation would require locking the multiple shards its members live on per fan-out. Lock granularity and hotspot behavior are the same; only the shard key differs.
- The REST gzip minimum compression threshold is set to 1KB (`gzip.WithMinLength`): below that length, a response plus the gzip header and insufficient entropy would end up larger.

### 13.4 Doc completion & defect fixes (2026-11-06)
- **Doc completion**: wrote back per the current code — §1.3 scope, §4 directory structure, §5 tables (new delete / favorites / emoji reactions / block / report / invite link / Push subscription), all §6 REST routes, the complete §7 WS frames; `docs/backend/后端需求规格.md`, `docs/frontend/前端技术方案.md`, `docs/ops/运维手册.md`, `web/README.md`, `server/README.md` updated in sync.
- **Fix: WS uplink 4 KB limit**: `chat.maxMessageLength` can be configured up to 5000 chars (over 4 KB in UTF-8), and the former `maxMsgSize=4096` would disconnect legitimate long messages outright with no `error` reaching the user; changed to 64 KB.
- **Fix: `user_change` frame unhandled in the frontend**: the server kept broadcasting nickname/avatar changes, but the frontend `ServerFrame` lacked that type and had no branch, so the real-time sync promised by the docs actually required a page refresh; the type and handling are now added (conversation peer, member cache, friends/requests, own multi-device).
- **Fix: own sent messages did not update the conversation list**: the sending client never received the "purely new message" `conv_change`, and the echo branch did not write `lastMessage*`, so the list preview / time / ordering stayed on the old message; also removed the incorrect "record read watermark on send" optimization, which would otherwise leave the server-side unread count permanently uncleared after forwarding into a conversation with unread messages.
- **Fix: new members saw "no messages yet" in the list after joining a group**: `initInboxes` only inserted an empty inbox row without syncing the current latest message as designed (§5); active join / being invited / auto-joining the public group on registration are now unified to write the latest preview and time, and push `last_read` to the latest without retroactively counting unread from before joining.
- **Fix: `FRONTEND_URL` parsing to empty caused a panic in password recovery**: with `FRONTEND_URL=","` or all-blank entries `FrontendURLs` was empty and `Forgot` indexed `[0]` out of range; `config.Load` now returns an error directly and prompts that at least one source must be configured.

### 13.5 Multi-client integration (2026-11-23)
- **Positioning**: Modernchat-new is the core project of the group; Modernchat-desktop (Tauri 2), Modernchat-mobile (Kuikly/KMP), SSO and Hub run independently but are components of it. New `docs/Client Integration Guide` is the cross-platform entry point.
- **CORS**: new `middleware/cors.go` echoes `Access-Control-Allow-Origin` only for `FRONTEND_URL` whitelist entries (never `*`, because credentials are used); preflight `OPTIONS` returns 204. Installed before rate limiting so preflight isn't counted against the 10/min auth limit. Shares the whitelist with WS Origin checks.
- **Sessions**: JWT claims gain `sid` (128-bit random); the `user_sessions` table (migration 0033) stores only sid, never the token. Rows are recorded lazily on first Auth / WS handshake, so the 7 token-issuing paths need no changes, and QR-login clients are attributed correctly by their first request. Old tokens without sid skip session validation (backward compatible).
- **Single-device sign-out**: `GET /api/me/sessions` lists sessions; `DELETE /api/me/sessions/:id` revokes the sid and kicks its WS (`Hub.KickSession`) without affecting other devices. Settings → Account gains the session list (L3, low-frequency, owner-only).
- **Client identity & version**: `X-Client-Platform` / `X-Client-Type` / `X-Client-Version` (WS query equivalents) are stored on the session; `GET /api/client/version` advises upgrades from `MIN_CLIENT_VERSION` without blocking old clients.
- **Contract sync**: `docs/api-spec.md` §3.2/§3.3/§6/§9, `web/src/types/proto.ts` and settings i18n updated in the same commit.
- **Security hardening (same batch)**: with session tables enabled, REST / WS / `/uploads` uniformly require `sid` — legacy JWTs without one are rejected (single-device revocation previously only set `revoked_at`, not `tv`, so old tokens stayed valid); `UploadAuth` now also checks `ActiveBySID` so a kicked device cannot keep reading attachments via cookie. One re-login required after upgrade.
- **Cohesion/coupling cleanup (2026-11-23)**: CORS and WS Origin each had their own normalization/allowlist implementation; now unified behind `middleware.NormalizeOrigin` / `OriginAllowed` (one implementation per security boundary). The store's raw `fetch('/api/auth/logout')` moved to `http.ts`'s `keepalivePost()` dedicated egress. Plugin proxy (`credentials:'omit'`) and image blob downloads remain intentional raw fetches with inline rationale. Legacy handlers importing `store` directly are queued as a separate refactor — out of scope for this batch.

### 13.6 Business rules back to the service core (2026-11-23)
First batch moves three subsystems behind the "consumer-defined narrow interface + single composition root + stub tests" pattern; handlers now only parse params and map status codes:
- **Sessions**: new `service/session.go` (`sessionRepo` narrow interface) owns the "current device" flag and the revoke flow (lookup sid → atomic revoke → return sid for WS kick). `api/auth/session.go` no longer imports `store`, depends on a `SessionManager` interface plus an **explicitly injected** `Notifier` (previously the constructor discarded the notifier and pulled it from the gin context via `notifyFor(c)`, which could panic on a type mismatch) — the same bypass in `user.go`'s `SetSessions` is fixed together.
- **Invite codes**: new `service/invite.go` owns range validation, expiry calculation, 12-byte CSPRNG generation and batch creation; the handler only maps sentinel errors to 400/404.
- **Sign out all devices**: `SessionService.RevokeAll` owns bulk session revocation; `UserHandler` no longer touches `SessionStore` directly.
- **Verification**: new `service/session_test.go` (current flag + three revoke branches); `go build` / `go test ./internal/...` green; REST response shapes and status codes unchanged. Heavy direct-store handlers (`conversation.go` ~80 calls, `auth.go` ~41, `admin.go` ~28) remain for later batches.

### 13.7 Architecture decoupling and horizontal-scaling groundwork (2026-11-25)
Four convergences, all with unit tests and build verification; REST response shapes and status codes unchanged. Every component stays independently runnable and integrates only through standard contracts:
- **Unified REST rate limiting**: six limit points (migration / QR polling / public plugins / email-code change / upload / AI) previously hard-coded in-memory buckets, multiplying quotas per instance. A `middleware.LimiterFactory` now injects Redis-backed shared quotas when available and in-memory otherwise, with per-purpose key prefixes. Server-plugin message sending reuses the same `MsgLimiter` and `u<uid>` key as the WS path, closing the bypass.
- **Cross-instance kick broadcast**: new `internal/cluster` (neutral event types + Redis Pub/Sub) plugged into `ws` through consumer-defined narrow interfaces (`EventBroadcaster`/`EventSubscriber`), wired only in `main`. `KickUser`/`KickSession` kick local connections then publish; peers kick only their own matches and never re-publish (random `nodeID` filters echoes). Publish failures only log a warning and degrade to single-instance, with the existing 5s per-frame check as a backstop; subscription failures retry with exponential backoff (200ms–30s) instead of giving up. Previously bans/sign-outs only dropped connections in the local process.
- **Business rules in core (second batch)**: new `service/favorite.go` (`favoriteRepo` narrow interface) owns message existence checks, favorite/unfavorite, empty-array fallback and limit normalization. `ConversationHandler` now depends on the consumer-defined `FavoriteManager` interface injected via `SetFavorites`, with a `MessageStore` fallback for tests. Added `service/favorite_test.go`.
- **Frontend reverse-dependency cleanup**: `AvatarBadge` was owned by `components/chat/` but reverse-referenced by non-chat views (`JoinView`/`AdminView`); moved to `components/common/` with all 12 imports updated, and the default tint switched to the `--td-brand-color` token.
- **Still out of scope**: the remaining direct-store calls in `conversation.go` (~70), `auth.go` (~41), `admin.go` (~28), cross-instance presence aggregation (Presence remains in-process) and the pull-model for very large groups — all continue as phase-two items per §9.5.

### 13.8 Code structure cleanup (2026-12-01)
No behaviour changes. Verified with `go build` / `go vet` / `gofmt` / `go test ./...` and the frontend's `type-check` / `oxlint` / `eslint` / `vitest` / `build`; REST shapes, WS frames, status codes and user-facing copy are untouched:
- **Handler helpers consolidated**: `internal(c, err)` (~250 call sites) and `randomToken` were living in `api/auth/auth.go`, while `parseConvID` / `parseMessageID` / `parseUint64` / `parseUint64Default` / `without` were parked at the bottom of the largest file, `api/chat/conversation.go`. All moved into `httpx/common.go` alongside `fail` / `bind`; both files return to their own responsibilities (same package, so no call site changed).
- **Single paging rule**: new `parsePaging(c)` (page/pageSize parsing, clamped to [1,100], defaults 1/20) replaces the three identical copies in `api/admin/admin.go` (users / plugins / audits).
- **Text helper moved to a leaf package**: new `internal/textutil` (`TruncateRunes`) replaces the duplicate implementations in `service/migrate.go` and `store/audit.go`, so neither layer has to depend on the other.
- **Redundancy removed**: deleted the custom `max` in `service/image_webp.go`, which shadowed the Go builtin (the project is on Go 1.26, where builtin `max` works for ints).
- **Migration gap clarified (2026-12-04)**: the repo has 0026 `legacy_migration`, 0027 `twofa`, then 0031 onward; there are no 0028–0030 files. The historical "0029 legacy migration tables / 0030 group-management columns" references are records written by the legacy-site upgrade script into `schema_migrations`, not repository files, so no placeholder migrations are added. `golang-migrate` executes by version number and does not require consecutive versions; new databases use the existing files in `server/migrations/`. The dual schema path in `cmd/server/main.go` (`RunMigrations` plus `AutoMigrate`) remains a phase-2 item — check the production `schema_migrations` state before changing it.

### 13.9 Friend domain rules in the kernel (2026-12-04)
Continues the §13.6 / §13.7 pattern of "consumer-defined narrow interfaces + single composition root + stub tests", moving friend relations from handler-direct-store into the service kernel. REST shapes, status codes and copy are unchanged:

- **New `service/friend.go`**: `FriendService` holds three narrow interfaces (`friendRepo` / `friendUserRepo` / `friendBlockRepo`, implemented by `FriendStore` / `UserStore` / `ModerationStore`; fake repos in unit tests). Request-conflict checks (self / block / two-way dedup), revival of rejected requests **in the correct direction** (only the `UserID==me` row is revived, the reverse leftover is left for `EnsureAccepted`), two-way acceptance with concurrent pending cleanup, and empty-array normalization now live in the kernel.
- **Sentinel errors isolate storage details**: `ErrFriendUserNotFound` / `ErrFriendSelf` / `ErrFriendBlocked` / `ErrFriendConflict` / `ErrFriendRequestGone` / `ErrFriendSelfDelete` map to 404/422/403/409 in the handler; duplicate-key errors are converted to `ErrFriendConflict` inside the service via `isDuplicateFriend` (`errors.Is(err, gorm.ErrDuplicatedKey)`), so the handler no longer depends on GORM.
- **Handler reduced to transport**: `FriendHandler` only holds `*service.FriendService` (the never-used `convs` field is removed), doing bind / service call / status mapping; the `notifyFor(c).InvalidateRelated` side effect stays in the handler (it depends on gin context), with business methods returning the applicant ID for cache invalidation.
- **Tests and verification**: added `service/friend_test.go` (empty-array normalization, self/block checks, both conflict types, revival direction, duplicate key, accept/reject state machine, self-delete guard); `go build` / `go vet` / `go test ./...` and the full frontend check suite are green.
- **Conversation lifecycle moved into the kernel (same batch)**: added `service/conversation.go` (`ConversationService` plus five consumer-defined narrow interfaces: `convStore` / `convUserStore` / `convFriendStore` / `convBlockStore` / `convMessageStore`). Single-chat admission (self / friend / two-way block), group-name validation with creator-as-owner initialisation, invite-link validity (length / existence / expiry / revocation), the owner-cannot-leave guard plus cleanup, and inbox initialisation (new members get the latest message preview and read cursor advanced, without inheriting historical unread counts) all moved out of the handler. `ConversationHandler` gained a `ConversationManager` narrow interface; `initInboxes` / `leaveCleanup` / `validInvite` are thin wrappers so the remaining call sites (Join / Invite / Kick) are unchanged, and notification side effects (`InvalidateMembers` / `ToUsers`) stay in the handler because they depend on gin context. Added `service/conversation_test.go`.
- **Still direct-store-heavy**: the remaining parts of `conversation.go`, plus `auth.go` and `admin.go`, continue as incremental work per §9.5.

### Realtime calls (WebRTC signaling, TURN / SFU)
- `call.*` and `call.group.*` WS frames cover one-to-one voice / video calls and group voice calls (mesh, one call per group conversation, max 32 members). The server only relays signaling, issues ICE / SFU config and settles quota; media flows through browser `RTCPeerConnection` (direct / P2P / TURN / SFU) and is never decoded or stored. Call state lives in Hub memory (5-min TTL fallback, callId dedupe, 60s no-answer timeout) and is not shared across instances; a disconnect ends the call / removes the member immediately.
- **ICE / SFU / forced relay**: `GET /api/call/config` assembles `iceServers` (voice-gateway short-lived TURN cached per user → static TURN → env TURN), `forceRelay` + `forceRelayUnavailable` + stable `forceRelayReason`, and `sfuUrl` (admin settings first, env fallback). When forced relay has no TURN, the client silently retries; with an SFU configured it falls back to SFU (voice too), otherwise it shows the reason and ends the call (never direct/P2P). Video with SFU uses short-lived `call.sfu` room tokens signed with `JWT_SECRET` (`internal/sfutoken`, bound to `callId` + user); SFU failures retry 10 times and exchange `call.diag` to decide responsibility.
- **Switching, screen share, quality**: `call.switch / call.switched` and `call.video-state / call.peer-state`; both cameras off >60s auto-switch to voice, either on auto-switch to video; screen sharing replaces the video track. Quality tiers 360P (default, 800 kbps cap) / 720P (1.5 Mbps) / 1080P (3 Mbps, admin/owner only) with 4s `getStats()` sampling, upgrade after two passes, immediate downgrade + 20s cooldown, camera `contentHint='motion'`; applies to P2P and SFU without SDP renegotiation.
- **Quota & records**: `call_quota` (voice default 300 min/month, video 60, 0 = unlimited; per-user voice override; admins/owners exempt) is checked on invite/accept/group join/switch; settlement subtracts `call.usage` / `POST /api/call/usage` reported seconds. Answered calls ≥1s write a `msgType=call` record message (`{peerId, mediaType, seconds, callerName}`, sender = caller). `call.transport` (every 3s) feeds the admin call connections list; admin drops send `call.ended{reason:"admin"}` + `notice`.
- **Read cursors**: `GET /api/conversations/:id/read-cursors` lets clients backfill "read / sent" state after reconnect or restart.

### Docs and SDK contract alignment
- **§8.3 SDK permission table updated to SDK v5**: added `ui:page` / `data` / `ai` / `conv:write` / `file:upload` and their APIs; the backend `ValidPermissions` (`server/internal/plugin/manifest.go`) is the install-validation source of truth and the frontend `web/src/composables/plugin/permissions.ts` is the call-mapping source of truth — both must stay in sync (a mismatch previously made the official power-kit example fail to install).
- **Two plugin event buses are distinct**: browser-sandbox user plugins receive `message:new` / `message:recall` / `presence` / `ui:action` / `message:action` / `conv:open` with browser WS frame payloads (`from` is an object); server plugins (WASM / webhook) only receive `message:new` emitted by `ws/dispatch.go` with `from` as a numeric user ID and a manifest restricted to that single event. Same event name, different payload shape — cross-platform plugins must not assume a shared structure. `presence` exists only on the user-plugin side; `conv_change` is a client WS frame, not a plugin event.

### 13.10 Backend stability hardening (2026-12-05)
- Migrations are embedded with `go:embed` via `server/migrations/embed.go`; `store.RunMigrations` uses an `iofs` source and fails startup on a missing source, dirty schema, or a version below `ExpectedVersion` (currently 52). `AutoMigrate` now includes the ownership-transfer table.
- Recall marking and unread rollback share one transaction; duplicate `client_msg_id` conflicts replay the stored message. Role changes take a real row lock, and admin ban/unban/reset use field-level updates with an expression-incrementing `token_version`.
- The in-memory limiter no longer clears all buckets every 10 minutes; WS handshakes use gin's proxy-aware `ClientIP()`. WASM uses a cross-runtime compilation cache plus a concurrency cap; the admin-configured AI timeout is honored. Mail guard fails closed and reset-link logging stores only a hash prefix.

### 13.11 Frontend & engineering gate hardening (2026-12-05)
- Optimistic messages use a monotonic local id; history paging is capped at 20 pages; virtual-list items re-measure when content changes. Upload presign has a 15s timeout and a global concurrency queue; the PWA keeps the previous cache; plugin deep links wait for page registration.
- Literal `|` in i18n copy is escaped, fallback locale is fixed, and login/2FA/SSO redirects use a same-origin allowlist. Token auditing is now a real gate; low-frequency chat panels are async components.
- `scripts/check-contracts.mjs --check` validates golden-sample fingerprints, versions and WS frames in CI. AI review fails closed without a key, integration tests fail on DB errors in CI, and releases enforce tag/version equality with explicit asset lists.
- Website i18n checks run in CI; Markdown is precompressed; plugin drift checks detect stale copies; installers enforce sha256 and executable bits and back up nginx config.

### 13.12 Group moderation moved into the kernel (2026-12-05)
- Added `service/groupmoderation.go` with `GroupModerationService` and two consumer-defined narrow interfaces (`groupMemberRepo` / `groupInboxRepo`). Role hierarchy, kick, mute, admin promotion, owner transfer and group config (name / announcement / avatar / mute-all) moved out of `api/chat/conversation.go`; the handler declares a `GroupModerationManager` interface and wires the service in its constructor.
- Service-owned sentinel errors are mapped by `groupFail` to 404 / 403 / 422 / 400 with unchanged messages and status codes. Avatar ownership is injected as an `owns func(string) bool` callback and mute time is passed in by the handler, keeping storage and the clock out of the kernel.
- WS notification side effects (`InvalidateMembers` / `ToUsers`) remain in the transport layer and keep their original order. Added `service/groupmoderation_test.go` covering the role matrix, self-actions, immutable owner, admin peers, mute/name/announcement bounds and the avatar callback.
- Not included: join/invite admission (needs the `maxGroupMembers` settings narrow interface), and the remaining direct-store usage in `auth.go` / `admin.go`.

### 13.13 Direct upload, CDN and admin permissions (2026-12-05)
- Presigned upload now covers `audio` / `sticker` / `video` in addition to `image` / `file`, with per-kind limits and mp4/webm/mov/mp3/m4a/aac/ogg/opus/wav extensions.
- Presigned PUT no longer sends site cookies (`withCredentials=false`), avoiding object-storage CORS credential preflight failures; multipart keeps auth cookies.
- `storage.publicBase` is used for public file URLs (CDN domain); a missing scheme gets `https://`, and Endpoint/Bucket is only the fallback. Presigned PUT still targets the storage endpoint because CDNs normally do not accept uploads.
- Upload progress card uses design tokens with a dark-mode fallback instead of a fixed dark surface.
- The admin role action is shown only to the owner; admins can edit ordinary users' nickname/email via `PUT /api/admin/users/:id`, but cannot edit admins/owner or change roles.

### 13.14 All login paths enforce 2FA and recovery-code fixes (2026-12-05)
- Password login, SSO exchange, legacy migration (`POST /auth/migrate-login`) and QR login (`POST /auth/qr/status`) all check `u.TwofaEnabled` before issuing a JWT; enabled accounts receive a short-lived 2FA ticket (`{twofa:true,ticket,method}`) and must pass `/auth/2fa/verify`. The QR path invalidates the QR session before issuing the 2FA ticket (atomic consume + explicit cleanup), leaving no replay window.
- Recovery codes in settings use a real newline (`join('\n')`) for display and download, one code per line.
- Added the missing `settings.twofaDisableLabel` / `twofaDisableHint` / `twofaDisableBtn` Chinese and English copy.

### 13.15 User governance moved into the kernel (2026-12-05)
- Added `service/useradmin.go` with `UserAdminService` and a `userAdminRepo` consumer-defined narrow interface (implemented by `store.UserStore`). Ban / unban / reset password / role change / profile edit business rules moved out of `api/admin/admin.go`; the handler declares a `UserAdminManager` interface and wires the service in its constructor.
- Service-owned sentinel errors (`ErrUserNotFound` / `ErrBanOwnerOnly` / `ErrBanDays` / `ErrEmailTaken` / `ErrAdminProfileOnly` / `ErrSelfRoleChange` / `ErrOwnerImmutable` / `ErrLastStaff`) are mapped by `userAdminFail` to 404 / 403 / 409 / 400 with unchanged messages and status codes.
- Password hashing is injected as a `hashFn func(string) (string, error)` callback and ban time is supplied by the handler, keeping bcrypt and the clock out of the kernel.
- WS notification side effects (`KickUser` / audit / slog) remain in the handler. Added `service/useradmin_test.go` covering profile edit, ban boundaries, unban, password reset with hash injection, and role-change validation.

### 13.16 Project tree, docs, tests and CI governance (2026-12-06)
- `docs/` is grouped into `architecture/` `backend/` `frontend/` `ops/` `collaboration/` `plugins/`; `docs/README.md` provides role-based reading paths and the authoritative scope of each document. The API contract remains `backend/后端需求规格.md`.
- `website/scripts/check-docs-sync.mjs` checks map parity between `sync-docs.ps1` / `.sh`, mirror freshness, unmapped docs, stale mirrors and broken `docs/*.md` links; CI runs it in the `repo` job.
- Integration tests moved to `server/tests/integration/`; frontend views grouped into `auth/` `chat/` `legal/` `settings/` `admin/`; WASM examples moved to `plugins/server-examples/`.
- `server/internal/README.md` records handler → service → store one-way dependencies, domain ownership and the Phase 2 `internal/api/<domain>` package split.
- Invariant: directory and reference changes only; REST/WS contracts and runtime behavior are unchanged.

### 13.17 Backend transport split into domain packages (2026-12-06)
- `internal/handler` is now eight domain packages: `internal/api/{auth,admin,chat,plugin,upload,site,user,migrate}`. `auth` covers 2FA / SSO / QR / sessions; `admin` covers settings / updates / invite codes; `chat` covers conversations / messages / group moderation / friends / moderation / stickers / group files; `site` covers site config / push / AI / health.
- Shared helpers moved to `internal/httpx`: `fail` / `internal` / `bind` / `parse*` / `validate*` / avatar checks / `randomToken` / `hashPassword` / `notifier` and the `Notifier` interface. Domain packages no longer import each other.
- Migration is call-site-free: each domain package has a `compat.go` with lowercase shims forwarding to `httpx`; moved files only changed their `package` line. Phase 3 removes the shims and updates call sites to `httpx.Xxx`.
- `router` now imports each domain package with aliases (`authapi` / `adminapi` / `chatapi` / `plugapi` / `uploadapi` / `siteapi` / `userapi` / `migrateapi`); route order and middleware are unchanged.
- Invariant: REST/WS contracts, status codes, error copy, audit and notification side effects are unchanged; `go test ./...` covers all domain packages, `httpx` and `router`.

### 13.18 Removing the split shims (2026-12-06)
- All `compat.go` files under the eight domain packages are deleted; 32 files now call `httpx.Fail` / `httpx.Bind` / `httpx.Parse*` / `httpx.Validate*` / `httpx.NotifyFor` directly, and avatar constants / the `Notifier` type come from `httpx`.
- Function values are handled separately: `admin.ResetPassword` receives `httpx.HashPassword` instead of the old shim.
- `internal/api/*` now depends only on `httpx` plus `service/store/middleware`; the `handler` package, all shims and temporary migration scripts are gone.
- `gofmt` / `go vet` / `go build` / `go test ./...` are green, including all domain packages, `httpx` and `router`.

### 13.19 RESTful resource endpoints (2026-12-06)
- New `docs/backend/RESTful规范.md` defines plural resource names, method semantics, idempotency, status codes, pagination, error bodies and a compatibility window (new endpoint first, old endpoint marked deprecated). Auth / 2FA / SSO / QR / WS / plugin ABI are explicit action exceptions.
- Admin user governance: `PATCH /admin/users/:id`, `PUT|DELETE /admin/users/:id/ban`, `PUT /admin/users/:id/role`, `DELETE /admin/users/:id/sessions`, `POST /admin/users/:id/password-resets`.
- Plugins / invites / announcements: `PATCH /admin/plugins/:name`, `DELETE /admin/plugins/:name/installations`, `PATCH /admin/invites/:id`, `POST /admin/announcements`.
- Compatibility: all old action endpoints remain deprecated aliases; shared handler cores (`setPluginGlobalDisabled` / `purgePlugin`) keep behavior, permissions, error copy and fields identical.
- Tests: `restful_routes_test.go` asserts 10 canonical routes + 8 aliases exist and that canonical routes stay inside the admin auth group.
- Next batches: conversations/members, ownership transfer, ops and online update follow the same pattern until client `minVersion` is raised.

### 13.20 RESTful batch 2: members / ops / online update (2026-12-06)
- **Member resources**: `POST /conversations/:id/members` (bulk), `PUT|DELETE|PATCH /conversations/:id/members/:userId` (join/leave/kick/role/mute, dispatching on whether the target is the caller), `PUT /conversations/:id/owner`, `POST /conversations/:id/invite-links`. Join/Invite/Leave/Kick/SetAdmin/Mute now share `joinCore` / `inviteCore` / `leaveCore` / `kickCore` / `setAdminCore` / `muteCore`, so old and new endpoints use one rule set, notification order and error map.
- **Ops**: `DELETE /admin/storage/orphans?dryRun=`; `GC` extracted `gcOrphansCore`, old `POST /admin/storage/gc` kept.
- **Online update**: `POST /admin/update-jobs`, `PUT /admin/update/channel` (Stable / Beta), `PUT|DELETE /admin/update/auto`. Source-build updates and live source watchers have been removed.
- **Compatibility & tests**: all old action endpoints remain deprecated aliases; new member/admin route tests assert canonical routes exist, aliases exist, and canonical routes stay inside the authed / admin groups.
- Invariant: permissions, error copy, status codes and WS notification order are unchanged.

### 13.21 RESTful batch 3: ownership transfer, conversation actions, announcement kernel (2026-12-06)
- **Ownership transfer workflow**: `GET|POST /admin/ownership-transfers`, `PATCH /admin/ownership-transfers/:id {status: accepted|rejected|cancelled}`, `GET /admin/ownership-transfers/staff`; respond/cancel now share `respondOwnershipCore` / `cancelOwnershipCore`, and the old `pending/transfer/respond/cancel/staff` paths stay deprecated.
- **Remaining conversation actions**: `DELETE /conversations/:id/messages?upToId=`, `PUT /conversations/:id/mute-all`, `PUT /conversations/:id/read-cursor`; `Clear` accepts the query parameter, old `clear/read/mute-all` stay as aliases.
- **Announcement kernel**: new `service/announce.go` (`AnnounceService` + `announceRepo`) owns trimming, the 1-1000 character rule and `store.ErrNoUsers` → `ErrAnnounceNoUsers`; `AdminHandler` injects `AnnounceManager`, while mail copy and WS broadcast stay in the transport layer. Added `service/announce_test.go`.
- **Tests**: admin/chat route tests now cover ownership and conversation canonical endpoints plus their deprecated aliases.
- Invariant: REST/WS contracts, status codes, error copy and notification order are unchanged.

### 13.22 RESTful batch 4: invite-link revocation and idempotent favorite (2026-12-06)
- **Invite-link revocation**: `DELETE /conversations/:id/invite-links/:token`; store adds `RevokeInvite` (only `UPDATE revoked=true`, no hard delete); creator or owner/admin only, the token must belong to the conversation, and a repeat returns 404.
- **Idempotent favorite**: `PUT /messages/:messageId/favorite` pairs with `DELETE`; old `POST` remains a deprecated alias. Favoriting still requires membership in the message's conversation.
- **Tests**: chat route tests cover the invite revocation endpoint, favorite PUT and the old POST; `go test ./...` is green.
- Invariant: error copy, permissions, status codes and notification side effects are unchanged.

### 13.23 Performance: light auth row and plugin list without blobs (2026-12-06)
- **Auth hot path**: `UserStore.ByIDBasic` now omits `avatar` (MEDIUMTEXT) and `avatar_thumb` (TEXT) in addition to `password_hash`; `Auth` uses this query. Each authenticated REST request reads ~256KB less avatar + 16KB thumbnail + 60B hash. `UploadAuth` already used it and benefits automatically.
- **Safe full-row writes**: the three 2FA `Save(me)` sites (TOTP secret, TOTP enable, email enable) reload via `ByID` first; `TwofaDisable` also takes `PasswordHash` from the reloaded row, so the light row cannot make password verification always fail.
- **Plugin list**: `ServerPluginStore.All` selects list-view metadata only and skips `wasm_data` (LONGBLOB, up to 8MB); new `AllBrief` (`name/version/enabled`) serves dependency lookup. Admin list and dependency resolution drop from N×8MB to KB scale.
- Contracts unchanged: response fields, permissions, error copy and 2FA behavior stay the same; `go test ./...` covers auth/middleware/store/plugin/serverplugin.

### 13.24 Session last-seen write throttling (2026-12-06)
- Every authenticated request previously ran one `SessionStore.Touch` UPSERT; busy users amplified writes.
- Added `middleware/session_touch.go` with a `touchThrottler` that writes at most once per SID per process every 60 seconds; `Auth` only calls `Touch` outside that window. Login already creates the row via `Activate`, so first-request behavior is unchanged, and every request still validates `ActiveBySID` (`revoked_at IS NULL`), so revocation semantics are unchanged.
- The throttle map evicts SIDs idle for 5× the interval when it exceeds 4096 entries, bounding memory.
- `session_touch_test.go` covers the 59s/60s boundary, per-SID independence, empty SID and eviction.

### 13.25 Admin overview count cache (2026-12-06)
- `GET /api/admin/stats` previously ran eight `COUNT` queries plus plugin tri-state stats on every refresh; frequent admin refreshes amplified DB load.
- `AdminHandler.statsSnapshot` now uses `sync.Mutex` single-flight loading with a 15-second window; concurrent requests run one query round under the lock, and any failure is not cached so the next request retries.
- Online count and uptime are not cached and remain per-request values from the WS hub / process start time.
- Trade-off: the overview may be up to 15 seconds stale, while refresh storms collapse into one query round; other admin list/detail endpoints are unaffected.

### 13.26 Admin handler split by responsibility (2026-12-06)
- `api/admin/admin.go` had grown to 615 lines with user governance, plugin management, announcements, audits and stats mixed together, making navigation and maintenance costly.
- Kept `admin.go` at 89 lines (types, constructor, shared audit helper and stats-cache fields) and moved 21 handlers into `admin_stats.go` (76), `admin_users.go` (282), `admin_plugins.go` (135), `admin_announce.go` (105) and `admin_audits.go` (23). Same package move: no new interfaces, no route changes, no request/response changes.
- `server/internal/README.md` entry table now lists the new files and the actual `api/chat` files (`conversation_create.go`, `conversation_prefs.go`, `members.go`).
- Invariant: REST/WS contracts, auth, status codes, error copy and all business behavior are unchanged; `go test ./internal/api/admin ./internal/router` passes.

### 13.27 Security hardening after review (2026-12-06)
- **Permission consistency**: online update execution `Start` now requires `requireOwner`, matching update channel settings / auto update. `Check` / `Log` / `Jobs` / `JobLog` remain read-only diagnostics for all admins.
- **Search robustness**: `fulltextPhrase` strips `+ - > < ( ) ~ * @` and quotes before constructing a BOOLEAN MODE phrase, falling back to LIKE when the result is empty. LIKE conditions now use `ESCAPE '!'` with `!` escaping `!`, `%` and `_`; see `store/search_helpers_test.go`.
- **Migration secret side channel**: `MigrateHandler` pre-hashes `LegacyAPISecret` with SHA-256 and compares fixed-length digests, removing the early return on length mismatch.
- **Metrics endpoint**: `metrics.Handler(token, allowEmpty)` returns 401 in production (`GIN_MODE=release`) when the token is empty; development keeps anonymous scraping. `metrics/handler_test.go` covers five auth combinations.
- **Presigned upload length**: `Presigner` gained `PresignPost`, which signs a MinIO `PostPolicy` with `SetContentLengthRange(1, kind limit)`. The handler keeps the legacy PUT `uploadUrl` and additionally returns `postUrl` / `postFields`; the frontend prefers POST multipart and falls back to multipart (not unbounded PUT) if signing fails. Legacy clients still use PUT, but new frontend + server close the issue.
- Invariant: REST response shapes, error copy and published contracts are unchanged; only permissions and boundary checks were tightened.

### 13.28 End-to-end encryption E2EE (per conversation, 2026-12-13; enabled by default + server-escrowed keys since 2026-12-16)
**Threat model**: originally designed to keep message bodies away from the server / database leaks / operator snooping; it does **not** defend a compromised client (XSS can still read the in-memory key while unlocked). The local private key is no longer persisted in plaintext: it is stored as a passphrase-encrypted blob in IndexedDB, reducing at-rest theft and legacy `localStorage` exposure. Since 2026-12-16 E2EE is **enabled by default**: new conversations default to `e2ee_enabled=1`, migration `0047_e2ee_escrow` backfills existing conversations, and the admin switch `e2ee.enabled` defaults to on. Alongside the original X25519 identity + per-member wrapping (legacy compatibility path below), the server provides **plan A escrowed conversation keys**: `GET /api/e2ee/conversations/:id/key` returns the plaintext CK (`key`) to verified members, so new devices and members need no passphrase identity or re-wrapping; in exchange, the server (admin) can decrypt with the escrowed key, which admin review relies on.

**Key hierarchy (practical, not Signal double-ratchet)**
- **Plan A escrowed CK**: one random 32-byte AES-256 key per conversation, sealed in `e2ee_conv_secrets` with the v2 format `v2:base64url(nonce12 || AES-256-GCM(KEK, ck))` where `KEK = HKDF-SHA256(master key, salt=convId 4 bytes big-endian, info="mc-escrow-ck-v2")` and AAD is `mc-escrow-ck-v2|<convId>`; prefixless legacy values are opened with `AES-256-GCM(master key, nonce12, aad="mc-escrow-ck|<convId>")` and lazily re-sealed as v2 on read. The master key comes from `E2EE_MASTER_KEY` or a `JWT_SECRET` derivation; previous master keys for rotation live in `E2EE_MASTER_KEY_PREVIOUS` (comma/semicolon/whitespace separated). Members receive `key` (base64url, no padding) on demand; the server generates and seals it on first access.
- **Identity key IK (legacy path)**: one long-lived X25519 pair per user. `ik_priv` (32 bytes) lives only in memory after unlock; the persistent copy is `PBKDF2-SHA256(passphrase, salt16, 310000) → AES-256-GCM(ik_priv)` in IndexedDB (`modernchat-e2ee/identity`). The server keeps another encrypted copy for cross-device restore and cannot decrypt it without the passphrase. `ik_pub` (base64url) is uploaded for others to wrap keys; restore must compare the decrypted public key with the registered one.
- **Conversation key CK (legacy path, deprecated)**: one random 32-byte AES-256 key per E2EE conversation; CKs are no longer persisted in plaintext localStorage (memory-only, fetched on demand from escrow). Legacy X25519 identity / per-member wrapping code stays only for old-data decryption (frontend modules remain lazy-loaded off the first screen) and can be removed once desktop/mobile confirm full migration. Distribution: `ECDH(ik_priv, peer_pub) → HKDF-SHA256(salt=convId, info="mc-e2ee-ck-wrap") → wrapKey → AES-GCM(CK)` per member; the recipient derives the same wrapKey with the sender's public key and unwraps CK.
- **Message encryption**: `AES-256-GCM(CK, nonce12, aad="mc-e2ee|<convId>|<purpose>")`; envelopes support `enc1.` + base64url(`[ver=1][nonce12][ciphertext+tag]`) and versioned `enc2.` + base64url(`[ver=2][keyId4][nonce12][ciphertext+tag]`); `e2ee_conv_secrets.key_id` tracks current version and old keys are archived in `e2ee_conv_secret_versions`; key responses include `keyId` and `keys:[{keyId,key}]`. Rotation assigns `max(current, historical keyId) + 1` and re-enabling a conversation with no encrypted history clears both the current and historical version tables in one transaction. The `enc1.` prefix is a self-describing content flag, so message fields are unchanged; the toggle adds a downstream `e2ee_state` frame, which is covered by golden contracts. Third-party clients (desktop/mobile) can send/receive with standard AES-GCM using the escrowed `key`, without X25519/PBKDF2.

**Server downgrade matrix** (when `content` starts with `enc1.` or `enc2.`): skip profanity / chatcard deep checks / media URL ownership; length checked on ciphertext under the 64KB frame cap; `mentions` cleared; preview fixed to `[Encrypted message]`; search excludes ciphertext; orphan GC skips media URLs reported by the client as protected.

**Limits**: attachments are not encrypted (images/voice/video/files carry plaintext URLs and file bytes are not E2EE-encrypted); no forward secrecy (a leaked CK exposes the whole conversation; CK rotation is supported via `POST /api/e2ee/conversations/:id/rotate` with historical key versions and `enc2.` envelopes); under escrow new members fetch the escrowed CK directly without re-wrapping (legacy wrapped-key mode needs an existing member to re-wrap); metadata (peers, time, `msgType`, ciphertext length) stays visible; the unlocked key remains in memory and is XSS-readable; a lost recovery passphrase is unrecoverable (no backdoor).

### 13.29 E2EE full-stack rollout (2026-12-13)
- **Principle**: zero protocol-field changes. Ciphertext is self-described by the `enc1.` content prefix; golden contracts and desktop/mobile copies need no sync.
- **Server**: migration 0042 creates `e2ee_identities` / `e2ee_conv_keys` / `e2ee_protected_urls` and adds `e2ee_enabled` to `conversations` (ExpectedVersion 41→42); seven REST endpoints with membership checks and strict public-key validation; WS handleChat/handleEdit skip profanity/card/media checks for ciphertext, clear mentions, cap length by bytes; encrypted previews are synthesized as `msgType=encrypted`; search excludes `enc1.%`; orphan GC skips client-reported protected URLs.
- **Frontend**: `optional/e2ee/` implements X25519/HKDF/AES-GCM; `stores/e2ee.ts` manages the keyring; send/edit async-encrypt and receive async-decrypt while preserving optimistic plaintext; `E2EEPanel.vue` offers passphrase setup, restore, toggle and key re-distribution; ciphertext shows placeholders in bubbles, previews and favorites.
- **Validation**: Go build/vet/test all green (new public-key and cipher-detection tests); frontend vue-tsc/oxlint/eslint/vitest 169 passed; bilingual docs and CHANGELOG synced.
- **Not done**: automatic key re-distribution (manual button for now), forward secrecy / double ratchet, GC reporting for URLs embedded in merged-forward cards (first version covers direct media only).

### 13.30 E2EE hardening and message-pipeline observability (2026-12-13)
- **Sender binding**: `fromPublicKey` on `PUT /e2ee/conversations/:id/keys` must equal the caller's `e2ee_identities.public_key`; unregistered or impersonated keys are rejected with 403.
- **Disable gate**: enabling still requires membership. Disabling is restricted to `role in {owner,admin}` in group chats so a single member cannot silently downgrade the group to plaintext; direct-chat member rows always have role `member` (`EnsureSingle` never creates owner/admin), so either member may disable in a direct chat. Toggles write `admin_audits` (`e2ee_toggle`).
- **State broadcast**: new downstream frame `e2ee_state {convId, enabled, byUserId}`, synced with `proto.ts`, golden contracts and desktop copies. Peers switch state in place and drop the cached conversation key.
- **Restore verification**: `GET /e2ee/identity` now returns `publicKey`; the frontend must verify the key restored from the backup blob before storing it locally.
- **Local storage**: the identity private key moved from plaintext `localStorage` to a passphrase-encrypted IndexedDB blob, unlocked per session; legacy plaintext copies are migrated and removed on unlock.
- **Rate limit**: all seven E2EE REST endpoints share a per-UID `e2ee` limiter to throttle bulk identity enumeration.
- **Outbox shutdown**: `RunOutbox` gets a cancellable context and WaitGroup; shutdown cancels dispatch and drains the current batch before closing the plugin runtime, Hub and DB.
- **Outbox metrics**: `/api/metrics` adds `modernchat_outbox_pending` / `processing` / `failed` / `oldest_pending_age_seconds` and `dispatch_total` / `dispatch_failed_total` / `dispatch_duration_seconds` (histogram), reusing the 60s TTL cache with no high-cardinality labels.
- **CI gate**: the `Auto Merge` job exits non-zero when `gh pr merge --auto` actually fails; a PR merged during retries still counts as success.

### 13.31 Agent conversation runtime P0 (2026-12-15)

**Positioning**: introduce an Agent as an approvable, auditable and revocable conversation participant. P0 delivers a **tool-less** text Agent with streaming; the tool registry, per-call approval, WASM execution, MCP and on-device Agent are layered on later. P0 is not a multi-Agent orchestrator, and Agents never enter the friend/account system.

**Corrections to the original proposal (based on current code)**
- There is no `participants` table. `conversation_members` only has `(conversation_id, user_id, role)` and every membership check keys off `user_id`; P0 therefore introduces `agents` + `conversation_agents` instead of shadow users or changing the member table.
- The declarative UI had **21 components** at that time (now **22** after adding `markdown`); `text` renders plain text only. Agent output stays plain text; `approval_card` belongs to P1.
- The existing `/api/ai/chat` proxy is **non-streaming**; P0 adds an OpenAI-compatible SSE client reusing `AI_BASE_URL` / `AI_API_KEY` / `AI_MODEL` / `AI_TIMEOUT_SECONDS` / `AI_ALLOW_PRIVATE`.
- WS frames carry no `seq`; reconnect uses the REST `afterId` cursor. P0 adds `agent_runs` + `agent_run_events` with `(runId, seq)` replay while the final reply still goes through the normal message table.
- Outbox is a single worker with a 2s fallback poll and batch 20; there is no "8 workers / 256 queue". P0 uses in-process semaphores (16 runs, 4 per Agent); P2 extracts `agentd`.
- `admin_audits` is an admin-action log with no hash chain. P0 adds `agent_audits`; the `prev_hash` chain lands in P1.

**Identity and binding**
- `agents`: `id, owner_id, name, avatar_color, model, system_prompt, enabled, rate_per_min, daily_limit, max_tokens, created_at, updated_at`; `(owner_id, name)` is unique.
- `conversation_agents`: unique `(conversation_id, agent_id)`. A user may only bind an Agent they own; the Agent owner, or a group owner/admin, may unbind. Unbinding hides the Agent without deleting history.
- Agents are not `conversation_members` and do not participate in friends, search, login, bans or user mentions; access control stays with human members.

**Messages and senders**
- `messages` gains `sender_kind` (default `user`) and nullable `sender_agent_id`. Agent messages use `sender_id=0` and snapshot `sender_agent_name` / `sender_agent_avatar_color` so renaming or unbinding does not break old bubbles.
- The final reply reuses `CreateWithInbox` (inbox, unread, outbox and `message:new` all reused); `clientMsgId` is `ar-<runId>` for idempotent retries.
- The `message` frame's `from` gains optional `kind/agentId/nickname/avatarColor`; plain user messages omit them for backward compatibility.

**Streaming and replay**
- `agent.invoke` first persists and broadcasts the invoker's prompt as a normal message, then starts a run: `agent_start(seq=0)` → `agent_delta(seq=1..n)` → `agent_end(messageId, seq=n)`. Failures/cancel/timeout use `agent_error` with an optional `messageId` when a partial reply was saved.
- Deltas are coalesced per **250ms or 512B**, written to `agent_run_events` (`PRIMARY KEY(run_id, seq)`, `last_seq` updated in the same transaction) and then broadcast, avoiding one DB write and WS frame per token. Clients dedupe by `(runId, seq)`.
- Reconnect: `GET /api/conversations/:id/agent-runs?limit=20` finds a `running` run, then `afterSeq` fetches the remaining events; live and replayed frames merge by seq. The final message is also recoverable through the normal `afterId` cursor.
- Cancel: `agent.cancel` cancels the upstream context; no partial message is saved, the run is marked `canceled` and audited. Timeout shares `AI_TIMEOUT_SECONDS`.

**Security and boundaries**
- E2EE conversations reject the server-side Agent (`加密会话暂不支持服务端 Agent`) before creating a prompt or calling upstream; on-device Agent is P4.
- P0 has no tools or external side effects, so prompt injection can only produce text; tool-output labelling and approval cards arrive in P1/P2.
- Agent output is untrusted plain text rendered through interpolation (no `v-html`), never through chat-card/media channels.
- Logs never contain prompt or reply text; audits store only sha256. Upstream URLs reuse the plugin SSRF checks and `AI_ALLOW_PRIVATE`.
- Quotas: message limiter 20/min + `rate_per_min` (per invoker) + `daily_limit` (per invoker per day); 16 concurrent runs per process, 4 per Agent. Over-limit invokes return `agent_error` instead of unbounded queueing.

**P0 acceptance**
- An `@agent` invoke in a DM/group streams `agent_delta` frames and ends with a `sender_kind=agent` message;
- Reconnect replays by `(runId, seq)` with contiguous, duplicate-free seq; the final message is also recoverable by `afterId`;
- Unconfigured AI, E2EE, non-member, unbound and over-quota paths all return `agent_error` without creating a run/message;
- `agent_audits` row count matches run transitions; repo checks (go test / vue-tsc / oxlint / eslint / contracts) are green.

**Known limits**
- No tools, approval or sandbox isolation; text-only Agent.
- Run state and semaphores are process-local; multi-replica deployments need session affinity (consistent with ADR-0001).
- No Markdown rendering for long replies.
- Audit chain, monthly partitioning, `agentd`, MCP and on-device Agent are not implemented.

### 13.32 Agent audit chain (P1, first slice, 2026-12-15)

- **Goal**: upgrade P0's row-level audit into an append-only hash chain that detects field tampering, middle-row deletion and tail deletion. No external anchoring or blockchain: for self-hosting the boundary is a separately stored chain head plus a verification endpoint.
- **Schema**: migration 0044 adds `prev_hash` / `hash` and `idx_agent_audits_hash` to `agent_audits`, and creates `agent_audit_heads(agent_id PK, last_hash, last_id, updated_at)`; `ExpectedVersion` 43→44 with AutoMigrate in sync.
- **Append**: `RecordAudit` first upserts the head (`INSERT ... ON DUPLICATE KEY`), then locks it with `SELECT ... FOR UPDATE`, computes `hash = sha256(canonical JSON{prev,runId,agentId,ownerId,conversationId,actorId,action,risk,status,inputHash,outputHash,detail,createdAt})`, inserts the audit and updates the head in one transaction. The row lock serializes concurrent appends so the chain cannot fork.
- **Verify**: `GET /api/agents/:id/audits/verify` recomputes each hash in ascending id order and checks `prev_hash` plus the head's last hash; it returns `{ok,count,brokenAt?}`. P0 rows with an empty hash are treated as pre-chain history and skipped; field edits, middle-row deletions and tail deletions all surface as `brokenAt`.
- **Boundaries**: chains are per Agent; the head and rows live in the same database, so an attacker with DB write access can change both (this design does not claim protection against write-capable attackers). No monthly partitioning or cold storage yet; the hash covers audit metadata only, never prompt/reply text.
### 13.33 Agent tool registry and OpenAI tool_calls parsing (P1, second slice, 2026-12-15)

- **Registry**: `internal/agenttool` defines tool metadata (name/description/parameters JSON Schema/risk). Names must match `^[a-zA-Z0-9_-]{1,64}$` (the OpenAI tools constraint); duplicate registrations and invalid risk levels fail fast. `Definitions()` emits the chat/completions `tools` array in a stable order.
- **Built-in tools**: P1 registers two — `conv_search` (in-conversation search, risk read, auto-executed) and `conv_send` (send a message as the Agent, risk write, requires approval). Execution is dispatched by name in the `ws` Agent run loop; the registry itself performs no IO.
- **Stream parsing**: `ws.parseAgentSSEChunk` parses both `delta.content` and `delta.tool_calls` (including `finish_reason`); `agentToolCallAccumulator` aggregates `id/name/arguments` fragments by `index`, and `Calls()` returns the complete JSON arguments for registry validation. P1 ships only the parsing library and tests without changing current Agent behavior; tool execution, approval frames and the approval card arrive in the third slice.
- **Boundaries**: tool names and parameter schemas are untrusted model input; validate them against the registry and cap parameter sizes before execution. Tool output is handled as untrusted data, like user messages.

### 13.34 Agent tool approval (P1, third slice, 2026-12-15)

- **Tool loop**: `runAgent` changes from one SSE call to at most 3 rounds of "model → tool → model". Requests carry `tools` (schemas from `internal/agenttool`) and `tool_choice=auto`; `parseAgentSSEChunk` aggregates `delta.tool_calls`, assistant messages include `tool_calls`, and tool results go back as `role=tool` + `tool_call_id`. After 3 rounds the run ends with "too many tool calls" while preserving the text produced so far.
- **Approval**: `write`/`external` tools first create an `agent_approvals` row (migration 0045) and broadcast `agent_tool_call` plus `agent_approval{pending}`. The invoker or a group owner/admin decides through `agent.approve`; the DB row plus an in-memory waiter wakes the run. Requests expire after 2 minutes; timeout/cancel marks the tool result as not approved and continues the model loop without executing the tool.
- **Execution**: P1 ships `conv_search` (read-only, auto-executed via `MessageStore.Search`) and `conv_send` (write, after approval sends a normal message as the Agent through the existing inbox/outbox). Tool output is fed back to the model as untrusted text, never concatenated into HTML.
- **Replay**: `tool_call` / `approval` / `tool_result` share the `agent_run_events` seq with text deltas; reconnect restores approval cards by `(runId, seq)`. `agent_audit_heads` records `tool.approval` / `tool.approved` / `tool.rejected` / `tool.timeout` / `tool.result`.
- **Boundaries**: tools still execute in the server process without WASM isolation (P2 `agentd` + sandbox); runs left `running` after a restart are not resumed (consistent with the P0 single-instance stance) and pending approvals are cleaned by timeout/cancel; P1 executes tools sequentially, not concurrently.
### 13.35 Agent WASM sandbox agentd (P2, 2026-12-15)

- **Process boundary**: adds a standalone `cmd/agentd`, HTTP + `AGENTD_TOKEN` Bearer auth, bound to loopback/internal networks only; the main service calls it through `internal/agentd.Client`. Without `AGENTD_ADDR`, `sandbox_echo` is unavailable while built-in `conv_search` / `conv_send` stay in-process, avoiding a big-bang migration of every tool.
- **Execution surface**: `WASMExecutor` loads a WASI module from `AGENTD_WASM_DIR/<tool>.wasm`; stdin carries the arguments and stdout the result. Each execution creates a fresh Runtime with `WithMemoryLimitPages` (64 MiB default), `WithCloseOnContextDone`, a timeout context, a 64 KiB output cap and an 8-slot concurrency gate. Tool names are regex-validated and module paths are checked with `filepath.Abs/Rel`; WASI exposes no network or host filesystem by default.
- **Approval integration**: `sandbox_echo` is `external` risk and only runs after the P1 approval card is approved; rejection/timeout skips execution. Its result returns to the model as a tool message.
- **Operations**: `/healthz` for probes and `/metrics` for `agentd_tool_total/errors/active`; the main service logs only "sandbox execution failed", never the input body.
- **Boundaries**: agentd shares no database with the main service and does no cross-host scheduling; there is no module signature/source verification (admins place modules and restart); no per-module quota beyond the process gate/memory/timeout. Slow tools occupy only agentd slots and the run goroutine, not Hub message dispatch.
- **Rust + Wasmtime pilot (`agentd/`)**: the same process boundary and HTTP contract (`/healthz`, `/metrics`, `/v1/execute` + Bearer + the three identically named metrics) rewritten in Rust + Wasmtime, as the first pilot for bringing Rust into the stack: the main service stays untouched, pointing `AGENTD_ADDR` at it is the whole switch, and failing over means killing that one process. Execution-surface differences are deliberate — modules are cached in-process by mtime + length and warmed up at startup (the Go build recompiles every call), timeouts use Wasmtime epoch interruption (100 ms granularity, `timeout_ticks` rounds up), the memory cap uses `StoreLimits`, a failed compile drops the cache instead of serving the old module, and `proc_exit(0)` counts as success. The HTTP layer uses `tiny_http` with one thread per request, reproducing "no HTTP concurrency cap + 8-slot gate + busy after 1s in queue". See `agentd/README.md` for the contract and the full difference list; the pilot is not covered by `check-version.sh` or the release package.

### 13.36 Agent SLO metrics (P5, first slice, 2026-12-15)

- **Metrics**: `/api/metrics` adds `modernchat_agent_slo_runs_total{status="started|done|failed|canceled"}`, `run_duration_seconds`, `first_token_seconds` (both histograms since 2026-12-18), `tool_calls_total` and `approvals_total`. All are process-local atomics with no user/conversation labels, avoiding high cardinality.
- **Collection points**: `handleAgentInvoke` counts started after creating the run; `finishAgentRun` counts done/failed/canceled and duration on a terminal transition; `agentBatcher` records first-token latency on the first text delta; `runAgentTool` / `runApprovedTool` count tools and approvals.
- **Use**: first-token P95, run success rate and tool/approval rates can be paneled in Prometheus/Grafana; the P0 first-token target becomes observable data, though this slice does not set a hard threshold.
- **Histograms (2026-12-18)**: `run_duration_seconds` and `first_token_seconds` were upgraded from sum/count to Prometheus histograms (`_bucket{le}` + `_sum` + `_count`). `metrics.hist` is hand-written with one atomic counter per bucket and lock-free reads, so `client_golang` is still not a dependency. Bucket bounds are fixed at `0.01/0.025/0.05/0.1/0.25/0.5/1/2.5/5/10/30/60/120/300` seconds, covering milliseconds through five minutes; the `_sum` / `_count` names are unchanged so existing dashboards need no edits, and `histogram_quantile(0.95, ...)` computes P95. The same mechanism covers outbox dispatch duration (`modernchat_outbox_dispatch_duration_seconds`). Buckets are emitted cumulatively — emitting per-bucket counts breaks quantiles, and `hist_test.go` locks that invariant.
- **Boundaries**: counts are per process (aggregate per replica, consistent with ADR-0001 single-instance); they reset on restart; histograms deliberately carry no Agent/user labels (high cardinality would blow up the series count) and only provide global quantiles — per-run latency still lives in the audit table and logs.

### 13.37 On-device Agent (P4, 2026-12-15)

- **Boundary**: E2EE conversations still reject the server-side Agent; P4 runs in the browser — decryption, generation and encryption all happen on the client, so the server sees zero plaintext bytes.
- **Protocol**: the on-device reply wraps a JSON envelope `{v:1,kind:"agent",agent:{id,name,color},text}` before encryption, then uses the existing `enc1.` envelope and is sent as the caller's normal `chat` message. WS/REST fields are unchanged; receivers decrypt and parse the envelope to render an Agent bubble.
- **Flow**: after selecting an Agent in an E2EE conversation, the prompt is sent as a normal encrypted message; the client feeds locally decrypted history plus the prompt to the on-device model, then encrypts and sends the reply as another `chat` frame. The sender's optimistic message keeps Agent display fields while the server echoes ciphertext.
- **Local model**: prefers the browser's built-in AI (Chrome Prompt API / `window.ai.languageModel`); when unavailable it falls back to a deterministic local echo, still with no network requests. **Decision (confirmed 2026-12-15)**: no WebGPU/WASM weights are bundled; the browser's built-in AI is the default P4 model backend. WebGPU/WASM weights remain optional future work and do not block P4 acceptance (the hard requirement is zero server plaintext).
- **Privacy**: the server sees only `enc1.` ciphertext and metadata (sender/time/length); Agent name, color and text stay inside the ciphertext. The trade-off is no server-side Agent audit/approval; on-device tools/sandbox are future work.
- **Zero-plaintext assertion**: the frontend `pushAgentEnvelope` requires `isCipher(wire)` before sending; any plaintext fallback fails and sends no frame. `TestE2EEAgentEnvelopeStoresOnlyCiphertext` (real MySQL) asserts the body is stored as `enc1.`, the DB/search contains no plaintext, and the conversation preview is `encrypted` with empty content.
- **Limits**: the server-side sender of an on-device reply is the user account, so rendering depends on the client parsing the envelope; no on-device streaming (single reply); older clients see JSON; search/preview/profanity remain placeholders for E2EE; `window.ai` availability varies by browser/region.

### 13.38 Agent market deep link (P5, second slice, 2026-12-15)

- **Single source**: `plugins/agents.json` holds the Agent market data (id/name/description/systemPrompt/quota/deepLink) and is copied verbatim to `website/public/content/plugins/agents.json` by `scripts/sync-plugins.mjs`; `index.json` stays plugins-only so the plugin market fingerprint check is unaffected, and `--check` now guards both sources.
- **Deep link**: `/app/chat?agent-name=<name>&agent-prompt=<system prompt>`. `optional/agent/preset.ts` only parses and clamps (name≤30, prompt≤4000), never navigates or persists; `ChatLayout` consumes it and strips the query so a refresh does not reopen it.
- **Human confirmation**: the deep link only prefills `AgentManagerDialog`; the user must click Create to POST `/api/agents`, and the new Agent is bound to the current conversation. A deep link cannot bypass owner/quota/approval checks.
- **Market page**: the website `/plugins` page now renders an Agent section from `agents.json`, showing name/description/prompt and generating deep links; unauthenticated deep links may lose the query through login redirect (currently consumed only on the logged-in chat page); no third-party Agent code is installed, only metadata is prefilled.

### 13.39 MCP external tool sources (P3, 2026-12-15)

- **Config**: `MCP_SERVERS` JSON (≤64KB), each server with `name/url/token/allowedHosts/timeoutSeconds/allowPrivate/risk`. Names are globally unique; the URL host must match `allowedHosts`; `allowPrivate` is off by default; `risk` only allows `external`/`write`, so MCP tools always go through approval.
- **Protocol**: `internal/mcp` implements JSON-RPC 2.0 over Streamable HTTP: `initialize` (stores `Mcp-Session-Id`) → `notifications/initialized` → `tools/list` → `tools/call`. Responses support both `application/json` and `text/event-stream` (data lines aggregated, selected by id). `plugin.SafeRequestFull` reuses the SSRF/header guard and adds an initial-host check — both the first hop and redirects must match `allowedHosts`, so domains outside the whitelist are rejected 100%.
- **Registration**: tools are discovered at startup and exposed to the model as `mcp_<server>_<tool>` (sanitized and deduplicated); `agenttool.Tool` gains `Source/Server`, and `runAgent` uses `Deps.Tools` (built-ins + MCP) instead of rebuilding the builtin registry every run.
- **Execution**: MCP tools are `external`/`write` risk and run via `mcp.Manager.Call` only after P1 approval; text content is concatenated as the tool result. Failures affect only that tool call and return an error result to the model; an unavailable MCP server never blocks startup.
- **Boundaries**: Streamable HTTP only, no stdio / long-lived SSE subscriptions; no MCP resources/prompts or sampling; no per-tool quota (timeouts bounded by the Agent run and MCP client); no automatic reconnect — restart the main service to rediscover.

### 13.40 Agent cross-conversation scheduled workflows (P5, third slice, 2026-12-15)

- **Table**: migration 0046 `agent_workflows` (owner/agent/conversation/name/prompt/interval/enabled/next_run_at/last_run_at/last_error), unique name per owner, interval 5–10080 minutes.
- **Scheduling**: `Hub.RunAgentWorkflows` calls `ClaimDue` every 30s; inside a transaction it selects due rows with `FOR UPDATE SKIP LOCKED` and immediately pushes `next_run_at` to `now+interval`, so a slow Agent is never claimed twice; `MarkRun` only updates `last_run_at/last_error`.
- **Execution**: the job sends the prompt as the owner's normal `chat` message (inbox/outbox reused), creates `agent_runs` and calls `runAgent`; the reply still goes through streaming, approval and the audit chain. Invalid membership, disabled/unbound Agent, E2EE, daily quota or a full concurrency gate writes `last_error` and skips the round without affecting other jobs.
- **Interaction**: REST management plus the Agent manager dialog's "scheduled workflows in this conversation" list/create/enable/delete; write tools without a human approval time out after 2 minutes and are not executed while the run continues.
- **Boundaries**: in-process scheduling on a single instance (consistent with ADR-0001); no cross-instance distributed lock; not second-accurate (30s poll plus claim-time advance); triggering does not depend on the owner being online (messages persist and push).

### 13.41 Reliable message outbox, dead-letter replay and bounded queue (2026-12-16)

- **Reliable delivery**: `messages`, inbox rows and `message_outbox` events commit in one transaction; a background worker claims rows with `SELECT ... FOR UPDATE SKIP LOCKED`, retries with exponential backoff, and reclaims after a 2-minute lease. Delivery is at-least-once; the frontend deduplicates by message id / clientMsgId. Environments without outbox (integration tests / degraded mode) use synchronous `DispatchNow`.
- **Dead letters and replay**: rows exceeding 10 retries stay in `failed`; added `GET /api/admin/outbox/failed` (redacted list) and `POST /api/admin/outbox/:id/replay` (failed rows only, reset attempts and requeue, audited).
- **Bounded queue**: server-plugin event broadcast and job side-effects moved from bare goroutines to a fixed 8-worker + 256-queue pool (`internal/bounded`); overload drops explicitly with a warning, and shutdown drains in-flight tasks.
- **Decision record**: see [ADR-0001](adr/0001-部署拓扑与消息投递.md); no Redis Streams or externalized state.

### 13.42 Chat hot-path performance and stability fixes (2026-12-16)

- **Connection recheck & idempotency**: WS connection rechecks share a 5s cache per `uid + sid + token_version` with singleflight (1万 connections model: ~2000 QPS → 250 QPS); new messages skip the initial `client_msg_id` SELECT and rely on the unique index, only re-querying on conflict; direct-chat block checks reuse the member list already fetched per frame (one direct message saves 2 DB round-trips, a group message saves 1). Panic/Goexit in a recheck leader is recovered in defer and wakes waiters.
- **Frontend hot paths**: `DisplayItemBuilder` reuses items by stable key, `ConversationRow` isolates row updates and sorting moves into the store write path (>80% reduction in sidebar per-message update cost); reconnect backfill collects pages then merges once; `E2EEPanel` / `AgentManagerDialog` / `AgentApprovalDialog` / `AddFriendDialog` are lazy chunks (chat route JS gzip 33.14 → 29.25 KB); E2EE crypto modules load on demand; WS reconnect adds full jitter; graceful shutdown sends a 1001 going-away frame.
- **E2EE naming alignment**: `E2EEIdentity` / `E2EEConvKey` / `E2EEProtectedURL` define explicit `TableName()`, `Conversation.E2EEEnabled` uses explicit column `e2ee_enabled`, fixing mismatches with production migrations.
- **Baseline tools & metrics**: added `server/cmd/wsbench`, `scripts/baseline-ws.k6.js`, `scripts/agent-slo-bench.mjs`; `/api/metrics` adds outbox, Agent SLO, heap and DB pool metrics; see ops manual §6.1.
- **Full log**: see `CHANGELOG.md` 0.14.0 and `[Unreleased]`.

### 13.43 Object storage direct-upload target host fix (2026-12-18)

- **Root cause**: browser direct uploads previously reused `storage.publicBase` (a CDN acceleration domain) as the upload target; the form POST hit the CDN root and was rejected (400 MalformedPOSTRequest / 403 AccessDenied). When a ~6 MB request was rejected mid-upload, Chrome surfaced `net::ERR_HTTP2_PROTOCOL_ERROR`, and the client retried 3 times as a network failure.
- **Fix**: `COSStorage.cosPostEndpoint` and `S3Storage.PresignPost` now target the storage origin host (`host` / the minio default URL) again; `uploadBase` / `rewriteUploadOrigin` are removed. `publicBase` is only used by `PublicURL` for read URLs; the API shape and frontend code are unchanged.
- **Invariants**: POST policies still carry `content-length-range` and signatures; the solution does not downgrade to unbounded PUT. Relay fallback still follows `storage.allowRelayFallback`.

### 13.45 Liveness / readiness probes split (2026-12-18)

- **Motivation**: ADR-0001 lists the `/livez` and `/readyz` split as follow-up work. The implementation only had `/api/health`, always answering `{"status":"ok"}`, so an orchestrator had a single signal for both restarting and shedding traffic — a database hiccup looked like a dead process.
- **Implementation**: `api/site/health.go` adds `Livez` and `Prober.Readyz`. The liveness probe touches nothing; the readiness probe pings `*sql.DB` within a 2-second timeout and uses `store.MessageOutboxStore.Backlog()` — the oldest `pending` event whose `next_attempt_at` is more than 5 minutes in the past is reported as `lagging` and returns 503.
- **Why a dedicated backlog query**: the outbox statistics in `/api/metrics` carry a 60-second TTL, so a stalled worker would still look healthy to a probe using them; `Backlog()` issues one uncached query, and events still in backoff (due in the future) count as zero lag, so only events that should have been delivered inflate the number.
- **Degraded modes**: `Outbox` is injected only when `Hub.OutboxEnabled()` is true — environments using synchronous `DispatchNow` never consume `message_outbox`, and failing them on backlog would shed them permanently. With `DB == nil` the check reports `unconfigured` but does not mark the instance unready (tests, embedded setups).
- **Boundaries**: the probes are unauthenticated and **bypass the maintenance middleware** — an instance in maintenance is still "ready" in the shedding sense; `/api/health` stays for old deployments and uptime monitors. With multiple instances readiness only reflects the local process (consistent with the single-replica ADR-0001).
- **Verification**: `api/site/health_test.go` covers liveness ignoring dependencies, DB failure, backlog above / below / default threshold, backlog query failure and the no-outbox case; `go build ./...`, `go vet` and the related `go test` packages pass.

### 13.46 Password hashing moved to Argon2id (2026-12-18)

- **Motivation**: `bcrypt` (cost 10) has no memory hardness, so offline brute force on GPUs/ASICs is far cheaper than with memory-hard hashes; it also silently truncates anything past 72 bytes — users believe they set a long password while only the first 72 bytes are checked.
- **Implementation**: the new `internal/passhash` package. `Hash` produces PHC strings (`m=19456,t=2,p=1`, 19 MiB / 2 rounds / 1 thread); `Verify` / `Check` accept both Argon2id and bcrypt (`$2a$` / `$2b$` / `$2y$`); `NeedsRehash` reports stale parameters. Every call site now goes through it (register, reset, SSO account creation, legacy migration, 2FA and password-change re-auth, owner password check) and no code calls `bcrypt` directly.
- **Parameter trade-off**: 64 MiB was rejected — logins are rate-limited per IP, but concurrent users still hold real memory, and 64 MiB × N OOMs a small VPS. 19 MiB already makes offline brute force far more expensive than bcrypt cost 10 while keeping a single verification in the tens of milliseconds.
- **Upgrade on login**: on success with `NeedsRehash` true, the hash is recomputed and written back through the new `UserStore.UpdatePasswordHash` (one column, **no** `token_version` bump). Using `SetPasswordAndBumpTV` would sign every device out and turn a routine upgrade into a mass logout.
- **Required migration**: `users.password_hash` was `VARCHAR(60)` (bcrypt's fixed length) while a Argon2id PHC string is ~97 chars. Migration `0048` widens it to `VARCHAR(255)` and the model follows with `size:255`; without it strict mode fails registration outright and non-strict mode truncates the hash into one that never verifies. `ExpectedVersion` 47→48.
- **Timing equalization**: unknown users still run `passhash.Check(passhash.Dummy(), ...)`; `Dummy()` uses a per-process random secret rather than a hard-coded string — a hard-coded value that a user could adopt as their password would break the "never matches" assumption.
- **Failure mode**: empty strings, malformed PHC and incompatible versions all return `ErrInvalidHash` and are treated as a mismatch — no panic, no fallback to plaintext comparison. Parameters like `m=0` / `p=0`, which would make `argon2.IDKey` panic, are rejected during parsing.
- **Invariant (do not regress)**: legacy migration still copies `$2y$` bcrypt hashes verbatim (only the verification entry point changed); it must not "re-hash during migration" because the migration process never sees the legacy plaintext.
- **Verification**: `passhash` unit tests cover round-trip, salt randomness, bcrypt compatibility and upgrade flag, parameter-change detection, ten malformed hashes and Dummy stability; the `service` migration test now asserts "bcrypt copied verbatim and verifiable, plaintext converted to Argon2id, placeholder rejects an empty password"; `go build ./...`, `go vet ./...` and `go test ./...` all pass.

### 13.47 Web UI component library fully switched from TDesign to Naive UI (2026-12-19)

- **Motivation**: after batches A–C moved buttons, inputs, overlays, selectors and similar controls to in-house `Ui*`, TDesign still remained for the auth `TForm`, admin `TTable`, locale/theme `ConfigProvider`, declarative nodes and icon package; that kept two theme systems and an extra icon dependency. Naive UI is the designated target library.
- **Dependencies**: removed `tdesign-vue-next` and `tdesign-icons-vue-next`; added `naive-ui` (2.45.3). No TDesign stylesheet is imported.
- **Project-owned design tokens**: new `web/src/assets/tokens.css` carries the complete light/dark `--td-*` variable sets (palette, font sizes, radii, sizes). The old prefix is kept so 600+ existing styles, `uno.config.ts` mappings and the plugin theme API (`ui:theme` / `api.theme.apply` allows only `--td-*`) need zero changes; `components/common/naiveTheme.ts` maps Naive UI common colors onto the same palette via `themeOverrides` + `darkTheme`.
- **Auth/forgot forms**: `TForm/TFormItem` → `NForm/NFormItem`, rules moved to Naive `FormRules` (confirm-password uses a `validator` returning `Error`), submit validates first then sends; the default 24px feedback-area min-height is tightened for the compact layout, and the register password hint becomes inline helper text.
- **Admin tables**: new `components/ui/NaiveTable.vue` (`NDataTable` + `NPagination`) keeps the existing `colKey`/`title`/`width` column shape, named cell slots, `pagination` + `page-change` and `row-click` semantics, so all five admin/group tables need no template rewrite; dark/light header and hover styles target `.n-data-table` selectors.
- **Declarative UI nodes**: `button/input/textarea/checkbox/switch/divider` use Naive controls (textarea via `NInput type="textarea"`, switch text wrapped in a label), `DeclarativeSelect.vue` lazily loads `NSelect` and falls back to a native `select` on failure; the renderer wraps its async chunk in `NConfigProvider` so locale/theme follow `prefs` without entering the chat entry bundle.
- **Config and icons**: `TdConfig.vue` / `i18n/tdesign.ts` replaced by `NaiveConfig.vue` (wraps auth and admin routes only); 39 icons moved to `components/ui/icons.ts` as inline SVGs (same export names, supports `size` and attribute fallthrough), removing the external icon dependency.
- **Docs synced**: README / AGENTS / frontend guide / UI design / plugin token contract (only `--td-*` may be changed by plugins) updated, including Chinese and English site mirrors.
- **Verification**: `vue-tsc --build` passes; oxlint 0 warnings, eslint 0 issues; Vitest 33 files / 309 tests pass; production build passes with the entry `index` chunk at 5.35 KB gzip and Naive UI split into auth/admin/declarative async chunks only (chat entry loads no component library).

### 13.48 Three-client sync: gate alignment, contract parity and E2EE behavior convergence (2026-12-19)

- **Background**: core `main` advanced to `0.14.x` (QR `bind`, 2FA, default E2EE, Agent streaming and tool approval) while desktop and mobile stayed on older baselines. This round aligned the three in the order "gates → docs/contracts → feature parity".
- **Gate alignment**: desktop gained the core's `AI PR Review` (Gatekeeper 0.9.2 / sensenova-6.9-flash, critical-only blocking), `Merge Authorization`, `Delete Merged Branch` workflows plus `.gatekeeper.yml` and `docs/collaboration/代码审查技能.md`; mobile's review workflow moved from Gatekeeper 0.9.1 / 6.8-flash-lite to 0.9.2 / 6.9-flash. Both client repos require admins to configure the `DEVELOPERS` variable and `GATEKEEPER_ACCESS_KEY` / `SENSENOVA_API_KEY` secrets (values match core, never stored in files); fail-closed without them is expected and documented in both READMEs.
- **Contract parity**: all three WS golden samples hash to `726df610…` (2026-12-15 version); desktop `contracts/ws-frames.json` and mobile `test/fixtures/contracts/ws_frames.json` are byte-identical to core.
- **Capability matrix**: desktop is now Tauri 2 + React 19 + shadcn/ui (Vue 3 fully migrated) with Agent streaming and tool approval; mobile merged the big branch (group admin / favorites / merge-forward / notifications), H5 E2EE uses real WebCrypto (placeholder removed), and QR confirmation supports camera scanning; all three clients converge on the core #181–#184 E2EE retry and pending semantics (see the Client Integration Guide).
- **Auto merge**: all three repos use "branch + PR → CI/AI review green → native auto-merge squash"; AI never approves or merges manually.

### 13.49 Removing Naive UI from the web app: a fully in-house UI layer (2026-12-27)

- **Background**: 13.47 only swapped one dependency for another — `NForm`/`NDataTable`/`NConfigProvider` still meant a second design system: 134 lines in `naiveTheme.ts` hand-aligned to `--td-*`, and a `:deep(.n-form-item-feedback-wrapper)` height hack in `AuthView`. Changing a token did not propagate. It also contradicted the project rule "extend `components/ui/Ui*` rather than add a component library".
- **Batch 1 · declarative renderer** (`components/declarative/`): `NButton`/`NInput`/`NCheckbox`/`NSwitch`/`NDivider`/`NSelect` → `UiButton`/`UiInput`/`UiCheckbox`/`UiSwitch`/native `hr`/`UiSelect`; the `textarea` node became a native element with `.mc-dtextarea`; `DeclarativeSelect.vue` was deleted (it only existed to lazily load `NSelect` with a native fallback); the render root no longer wraps `NConfigProvider`, so the module no longer depends on prefs or locale bundles.
- **Batch 2 · auth & forgot password**: `NForm`/`NFormItem` → native `<form>` + new `UiFormField` (a field shell that only renders the control and the error line; the caller owns the error string and the shell passes `invalid` through a scoped slot). Rules became a `validators` map matching the old behavior (validate one field on blur, all on submit, clear resolved errors as values change, reset on mode/step switch). `UiInput` gained a `blur` event (an empty value never fires `change`). Neither page wraps `NaiveConfig` anymore.
- **Batch 3 · admin tables**: new `UiTable` (native `table`, `table-layout: fixed`, column widths via `colgroup`, a generic SFC `generic="T extends object"` so callers get their real row type) and `UiPagination` (first and last page always visible, one neighbour on each side, gaps collapsed, at most 7 cells; page size switched with `UiSelect`). The contract matches `NaiveTable` (`colKey/title/width`, named slots, `pagination` + `page-change`, `row-click`, `#empty`), so the five admin tables needed no template rewrite; header/hover/tabular-number styling moved from `.n-data-table` selectors into the component itself.
- **Removed**: the `naive-ui` dependency (21 transitive packages), `NaiveConfig.vue`, `naiveTheme.ts`, `naiveTheme.test.ts`, `NaiveTable.vue`.
- **Measured** (`npm run build`, compared with the batch-2 output): the `AdminView` chunk went from 579.82 kB to **106.00 kB** (gzip 154.64 → **24.35 kB**); total output from 1633.2 kB to **1171.2 kB**, gzip 503.8 → **377.5 kB** (-126.3 kB). The chat entry is unaffected (the library had already been pushed into lazy routes).
- **Verification**: `vue-tsc --build` passes; `oxlint`/`eslint` clean; Vitest 398 cases (including the new `UiTable.test.ts` with 6 cases covering both cell paths, empty state, loading state, page events and row clicks); the bundle no longer contains `n-data-table`/`n-form-item`/`n-pagination`.
- **Rollback**: the three batches are separate commits and can be reverted independently; `UiTable` keeps the full `NaiveTable` contract, so reverting one batch does not affect the others.

## 14. Refactoring roadmap and phase log (from 2026-12-21)

This section is the single source of truth for structural refactoring: findings, priorities, phases, and the verification/rollback contract for each phase. **Refactoring changes structure only, never external contracts** — REST shapes, WS frames and the database schema stay untouched here; anything that changes a contract follows the normal process in the Backend Requirements Spec.

### 14.1 Findings (reproducible measurements)

| Area | Lines | Note |
|---|---|---|
| `server/` | 63,114 | Go incl. tests; `internal` ≈ 59.6k (`service` 17,174 / `api` 14,572 / `store` 7,587 / `ws` 7,293) |
| `web/src/` | 50,839 | Vue SFC + TS |
| `website/` | small | Marketing site, no component library, stable structure — out of scope for now |

Oversized files (one file carrying three or more responsibilities): `AdminView.vue` 4,176, `stores/conversations.ts` 2,227, `SettingsView.vue` 2,046, `core/network/endpoints.ts` 1,204, `service/updater.go` 1,833 (pre-refactor), `ws/dispatch.go` 1,191 (pre-refactor), `store/conversation.go` 1,202, `router/router.go` 731 (231 routes).

Structural problems by priority:

- **P0-1 Inverted layering / duplicated directory semantics**: `core/network/http.ts` imported `'../../api/uploadWithProgress'`, i.e. `core` depended on `api`, while `web/src/api/` held nothing else.
- **P0-2 Duplicated implementation**: `formatDuration` existed in both `composables/format.ts` and `components/call/logic.ts` with different rounding (`format.ts` rounds and clamps negatives, `logic.ts` took a raw modulo and rendered `00:59.6` for fractional seconds).
- **P0-3 Oversized files**: the two backend files above had reached "read two thousand lines to change one behaviour"; splitting within the same package changes no behaviour and is immediately low-risk.
- **P1-1 Docs/code drift**: the Frontend Guide declares `web/src/features/{chat,contacts,settings}` the business layer and asks new files to land there, but the repo has three READMEs and zero implementation files; everything still lives in `components/chat/*`.
- **P1-2 Four copies of IndexedDB boilerplate**: `stores/messageCache.ts`, `composables/uploadCache.ts`, `composables/videoPosterCache.ts`, `stores/e2ee.ts` — with inconsistent fallbacks.
- **P1-3 Uneven API test coverage**: `api/plugin` and `api/user` have no test files; the 4,176-line admin view is backed only by `AdminGroupsPanel` and a handful of Go tests.
- **P2-1 God objects**: `conversations` store and `AdminView.vue` mix state, fetching, merging and rendering hooks with no unit-testable pure layer.
- **P2-2 Monolithic route registration**: 231 routes in one 731-line file.
- **P2-3 Mixed response helpers**: 233 raw `c.JSON` sites next to 738 `httpx.*` calls.

### 14.2 Goals and non-goals

Goals: one responsibility per file (target ≤ 800 lines for new code), one implementation per concept, one meaning per directory, no performance regression. Non-goals: no contract or schema changes, no new dependencies or framework swaps, no pure formatting churn, and no forcing handlers that legitimately use `store` directly to detour through `service`.

### 14.3 Priority, verification and rollback

| Change | Priority | Risk | Verification | Rollback |
|---|---|---|---|---|
| Same-package file splits (`updater`, `dispatch`) | P0 | Low (bodies preserved verbatim) | `gofmt -l` / `go build` / `go vet` / package tests | per-file `git revert` |
| Frontend layering fix (`uploadWithProgress`) | P0 | Low | `vue-tsc` / related vitest | `git revert` |
| Dedupe `formatDuration` | P0 | Low (only fractional seconds change) | new regression assertions + full vitest | `git revert` |
| Add version-logic tests | P0 | None (tests only) | targeted `go test -run` | delete file |
| Shared IndexedDB wrapper | P1 | Medium (local caches and key store) | existing cache tests + new unit tests + manual smoke | `git revert` |
| Converge `features/` | P1 | Medium (many import changes) | `vue-tsc` + full vitest + manual smoke | revert by directory |
| Split `AdminView` into tab components | P2 | Medium-high (UI behaviour) | per-tab manual regression + screenshot diff | revert per tab |
| Split `router.go` into registrars | P2 | Low | `go build` + route-list diff (still 231) | `git revert` |

### 14.4 Phases

- **Phase 1 (completed, see 14.5)**: the three P0 items, clearing the two-thousand-line files and the inverted dependency first.
- **Phase 2 (dedupe and extract)**: shared `web/src/core/storage/idb.ts`; move the remaining pure logic of the `conversations` store into unit-testable modules; add contract tests for `api/plugin` and `api/user`.
- **Phase 3 (directory convergence + admin split)**: end the `features/` dual-track by either migrating `components/chat/*` into `features/chat/` or revising the guide to drop `features/`; then split `AdminView` per tab following the existing `AdminSettingsPanel` / `AdminGroupsPanel` precedent.
- **Phase 4 (backend registries and response helpers)**: split `router.go` into per-domain registrars with an unchanged route count; converge raw `c.JSON(gin.H{...})` onto `httpx`.

Each phase lands as a separate commit unit (consecutive commits on one branch, or its own branch and PR — the latter while the previous phase's PR is still open), so any phase can be reverted alone; no opportunistic refactoring across phases.

### 14.5 Phase 1 log (2026-12-21)

- **`service/updater.go` 1,833 → 7 files**: `updater.go` 462 (types, constructor, capability/mode, `Status`, version comparison), `updater_release.go` 246 (`Check`, GitHub requests, asset picking), `updater_run.go` 236 (unified entry for both modes), `updater_archive.go` 419 (extract, replace, directory swap), `updater_source.go` 278 (one-shot clone workspace and source build), `updater_restart.go` 148 (restart and `beforeRestart`), `updater_exec.go` 105 (exec/file helpers). Same package, signatures and bodies untouched.
- **`ws/dispatch.go` 1,191 → 5 files**: `dispatch.go` 249 (rate limiters, `clientFrame`, `Dispatch`, error/`messageFrame`), `dispatch_chat.go` 341 (chat uplink and content checks), `dispatch_topic.go` 283 (typing/read/recall/delivered/edit/reaction), `dispatch_push.go` 183 (offline push collection and the fixed worker pool), `dispatch_guard.go` 172 (connection re-check and membership guards).
- **Frontend layering**: `web/src/api/uploadWithProgress.ts` → `web/src/core/network/uploadWithProgress.ts` (test moved too); `core/network/http.ts` now imports it from the same directory, and `web/src/api/` disappears.
- **Duration formatting**: the second implementation in `components/call/logic.ts` is gone and re-exports `composables/format`; regression assertions added (`59.6` → `01:00`, `-3` → `00:00`).
- **Version tests**: new `server/internal/service/updater_version_test.go` covers `compareVersion` (11 cases incl. symmetry), `versionParts` (6) and `pickReleaseAsset` (5), which decide "is there an update" and "which asset to download" but had no direct tests.
- **Completeness check**: the split was validated by comparing the multiset of non-empty lines before and after, confirming nothing but the added `package`/`import` headers changed.
- **Verification**: `gofmt -l` clean, `go build ./...`, `go vet ./...`, `go test ./internal/ws ./internal/service` and the full `go test ./...` pass; `vue-tsc --build` passes; `oxlint` 0 warnings; Vitest 38 files / 358 tests pass; `contracts/` fingerprints unchanged.
- **Rollback**: no data or contract changes; any file can be reverted on its own.

### 14.7 Performance work log (2026-12-21)

**Frontend message merge (`stores/messageMerge.ts`)**

- **Problem**: every incoming batch of server messages cost four full-table passes — `new Set(list.map(id))`, `new Map(filter(clientMsgId))`, `list.sort()`, and `rebuildMsgIndex()` (a full index rebuild). With an 800-message cache cap and a dozen batches per second in busy groups, all four ran on the main thread and showed up as dropped frames during scrolling; confirming one optimistic message took the same full-table path.
- **Change**: dedupe / confirm / order / trim moved into the pure `mergeServerMessages`, same semantics (server messages ascending, pending last, confirm by clientMsgId): dedupe and pending matching reuse the store's existing `msgIdx` / `msgByClient` (O(1)); only the handful of newly arrived messages is sorted, then merged with the already sorted run (`O(n + k log k)`); the call returns inserted/confirmed/dropped so the caller can update the index incrementally. The only fallback is out-of-order acknowledgements (server id below the local max), where behaviour matches the old code exactly.
- **Invariant guard**: the realtime push paths (receiving your own echo, finishing an Agent stream) append directly to the list, so it can temporarily look like "server → pending → server" or have an unsorted prefix. The merge first scans the server prefix and checks its ordering, pulling any positive-id message stranded behind pendings into the merge run (otherwise it would be filtered out as pending and silently disappear); an unsorted prefix, or an acknowledgement id below the local max, falls back to a full sort exactly like the old code.
- **Benchmark** (in `web/src/stores/messageMerge.test.ts`, comparing against the pre-refactor algorithm including its index rebuild, averaged over 300 rounds):
  - 800 cached + 20 new messages per batch: 0.101ms → 0.017ms, **6.08x**
  - 800 cached + 1 optimistic confirmation (every send): 0.076ms → 0.011ms, **6.84x**
  (8.37x / 8.74x before the invariant guard; the guard spends roughly 1.3x more time so that no write path can lose messages by breaking the order.)
- **Unchanged**: E2EE decryption backfill, conversation preview backfill, cache persistence cadence and the `hasMore` decision keep their exact semantics; only ordering and index maintenance changed.
**Frontend sidebar ordering (`stores/conversationOrder.ts`)**

- **Problem**: every message went through `reorderConversation`, which `slice()`d the ordered array, inserted the conversation and assigned it back to the `shallowRef`. An active conversation is usually already at the top or in a stable slot, so each message swapped in a fresh array and made the sidebar v-for re-diff the whole list (500 conversations in a busy account).
- **Change**: new `isConversationInPlace` / `reorderConversationList` — the array is already sorted, so comparing the two neighbours is enough to know the position did not change; in that case `null` is returned and the store **neither copies nor assigns**, so Vue never sees a new array. Only a real move copies and reorders, keeping untouched conversation references stable so row components can skip updates. System conversations (type 3) count as in place.
- **Benchmark** (`conversationOrder.test.ts`, 500 conversations, 1000 consecutive frames without a move): 1.8µs → 0.2µs per frame, **8.1x**; a deterministic case also asserts that 100 frames all return `null`, i.e. zero array replacements and zero full-list diffs.

**Frontend local message search (`stores/localSearch.ts`)**

- **Problem**: search runs on every keystroke. The old loop called `content.toLowerCase()` per message — 20k messages × 5 keystrokes means 100k temporary strings on the main thread. Worse, a single-conversation search still called `loadAllCachedMessages()` and `getAll()`-ed the whole IndexedDB cache before filtering by prefix (tens of thousands of messages deserialized, with a `readwrite` transaction blocking cache writes).
- **Change**: new `stores/localSearch.ts`. `contentMatches` caches the lowercased body per message id and invalidates on content string identity (edits, decryption backfill and refetches all swap the string); the cache is capped at 20k entries and cleared past that. `searchableMessage` centralises "stored / not recalled / not pending / text / not ciphertext" (previously duplicated between the in-memory and cached paths). Single-conversation search now reads one record via `loadCachedMessages(scope, convId)`; the global search keeps the full read plus its 5-second TTL.
- **Benchmark** (`localSearch.test.ts`, 20k messages typing five keywords, averaged over 20 rounds): 12.9–13.3ms → 6.0–6.1ms, **2.15–2.22x**.
- **Data volume**: a single-conversation search now reads 1 cache record instead of the whole cache store — roughly 40k rows down to 800 with 50 cached conversations at 800 messages each.

- **Three old defects fixed on the way**: a duplicated id inside one batch used to be inserted twice; trimming used to rebuild `maxIdByConv` to a smaller value (it is now monotonic, so the read watermark cannot regress); a positive-id message appended behind a pending bubble used to be rescued by the full sort, whereas merge-only would lose it — now covered by the invariant guard.

### 14.6 Phase 2 log (in progress, 2026-12-21)

Done:

- **`web/src/core/network/endpoints.ts` 1,204 lines → `endpoints/` directory**: `types.ts` (552, all interfaces and types in one place), `auth.ts` (106), `user.ts` (24), `chat.ts` (171), `agent.ts` (37), `plugin.ts` (83), `admin.ts` (179), `site.ts` (39), with `index.ts` as the barrel so `@/core/network/endpoints` import paths stay unchanged. Private per-domain helpers (`agentPath` / `convAgentPath` / `workflowPath`) moved next to their callers; the type file now holds declarations only.
- **New `ws` pure-function tests**: `resolveMentions` (non-member/self/zero/duplicate/20-cap) and `hitBlockedWord` (empty word list, empty entry, case sensitivity) had no direct tests, yet they decide who receives a mention and whether a message is blocked.
- **Local checks aligned with the CI strict profile**: full-tree `gofmt -l .`, plus `staticcheck` (0.8.2, same as CI) and `go test -race`, all clean.
- **New `api/plugin` pure-function tests**: `decodeStringList` (empty/blank/malformed JSON/wrong type), `jsonSetEqual` (order-insensitive, count and element differences, duplicates) and `validPluginDataKey` (empty/boundary/CJK counted by rune). The package had no tests at all, yet these three decide dependency parsing, whether permission changes are audited, and whether a plugin data key is valid.
- **i18n key-parity guard**: `web/src/i18n/parity.test.ts` flattens `zh-CN.ts` / `en-US.ts` recursively and asserts both leaf-key and group-path sets are identical, plus a self-check that the flattened result is non-empty and contains a known key (so an import-shape change cannot make the comparison vacuously pass). Previously "add keys to both locales" was only a convention; a missing key silently fell back to the base locale and was only noticed by users.
- **`server/internal/store/conversation.go` 1,202 lines → 7 files**: `conversation.go` (132, type and basic reads/writes), `conversation_member.go` (256, membership/roles/mute/kick), `conversation_prefs.go` (182, inbox, prefs and read watermarks), `conversation_invite.go` (52, invite tokens), `conversation_single.go` (90, direct-chat key and de-duplicated creation), `conversation_view.go` (365, list-view paging/preview/member-count assembly), `conversation_system.go` (175, system conversations and the default group). Same-package split with untouched function bodies; the non-empty-line multiset check shows nothing added or lost.
- **New conversation-rule tests**: `IsPublicGroup` (nil, direct chat, missing name, different name, default group) and `CanBypassMuteAll` (owner/admin bypass, plain member in a normal group denied, missing member row denied). The latter decides mute-all exemption, where a wrong answer hands a plain member an opening; only its DB branch had indirect coverage before.
- **Root `.gitignore` gained `*.tsbuildinfo`**: `web/.gitignore` had it, the website side did not, so `vue-tsc --build` left untracked artifacts.
- **IndexedDB open logic consolidated into `web/src/core/storage/idb.ts`**: `messageCache` / `uploadCache` / `videoPosterCache` each had their own open + upgrade + fallback code with different behaviour — `uploadCache` cached the `null` from a failed open forever (one transient failure killed the cache for the session) and ignored version changes, while the other two handled them. All three now use `createIdbOpener`: missing `indexedDB` / a throwing open / `onerror` / `onblocked` all fall back to null and the failure is **not** cached (next call retries); `onversionchange` closes and clears the connection; the upgrade callback stays with each cache and only creates stores. New `idb.test.ts` (6 cases) covers these branches. The key store `stores/e2ee.ts` deliberately stays out — it is isolated from caches by database name, and clearing a cache must never touch keys.

Lesson from phase 1 is now part of the checklist: the first PR run failed at the `gofmt` step because `updater_version_test.go` lacked a trailing newline — the local check had only covered package directories, not the whole tree.

Remaining (following the 14.3 risk contract):

- Handler contract tests for `api/plugin` and `api/user` (reusing the `database/sql/driver` stub approach from `api/admin`). That stub is package-private to `api/admin` today; copying it would create fresh duplication, so lifting it into a shared test package (e.g. `internal/dbkit`) is the prerequisite for this step.
- Keep moving the `conversations` store's pure logic into unit-testable modules.

### 14.8 Backend request-plane performance log (2026-12-23)

Phases 1 and 2 were about structure (splitting files, moving layers); this phase is about the **fixed per-request cost** — the CPU that cannot be avoided by sending fewer requests and that multiplies by QPS. Every change here is contract-free and migration-free, and can be reverted individually with `git revert`.

**1. JWT verification fast path (`middleware/jwt_fast.go`)**

- **Problem**: `ParseToken` runs on **every authenticated request** (REST Auth, `/uploads` media auth, WS handshake) and previously always went through the generic `golang-jwt` parser: header JSON-decoded and the algorithm picked by reflection, claims decoded into `map[string]any` (one boxed value plus a `float64` conversion per field). A `/uploads` request itself only takes tens of microseconds, so this was pure fixed overhead.
- **Change**: the project issues exactly one token shape (HS256 with five fixed claims). "Header segment byte-identical to the canonical `{"alg":"HS256","typ":"JWT"}`" is used as the applicability test; on a hit the fast path does its own base64 decode → constant-time `hmac.Equal` → one structured JSON decode. Non-canonical headers (for example tokens issued by other tooling with a `kid`) fall through to the generic parser, so compatibility is unaffected.
- **Security**: HS256 only, and the byte-exact header compare rules out `alg:none` / `alg:RS256` confusion outright; `uid` and `exp` are value fields with an explicit reject-zero check, `tv` is a pointer so "missing" is distinguishable from "0", and a missing field is rejected (the generic parser would silently take the zero value); `exp` semantics match the library (`now >= exp` is expired).
- **Benchmark** (`BenchmarkParseToken` vs `BenchmarkParseTokenViaLib`, `-cpu=1 -count=3`): 8.0–8.3µs / 2824B / 59 allocs → 3.9–4.4µs / 1600B / 17 allocs, **≈2.1x**.

**2. Lock-free reads in the rate-limit table (`middleware/limiter.go`)**

- **Problem**: `LimiterStore` used one `sync.Mutex` around a plain map, and every rate-limit call site (login/register/recover by IP, messages by user, plugin install by user, Web Push) shared that lock — only one goroutine could look up a bucket at a time. The bigger the table and the higher the concurrency, the worse it got: at 8 cores the `ns/op` for 256 distinct keys was 1.9x worse than single-core (the mutex bouncing between cores).
- **Change**: `items` became a `sync.Map`, per-entry last-access time became an atomic nanosecond timestamp, and the read path takes no lock at all; only "create the first bucket" and "bounded eviction" hold `insertMu`. An atomic `count` tracks the entry count (`sync.Map` has no `Len`), and a test asserts the count never drifts from the actual number of entries — eviction depends on it.
- **Invariants**: the bound (100k keys) and the eviction policy are unchanged — sweep buckets idle for 30 minutes first, and only if still over the limit evict the oldest 10% by last access; never random deletes (otherwise an attacker could reset their own quota with a key flood). Concurrent first requests still create exactly one bucket (double-check under `insertMu`).
- **Benchmark** (`BenchmarkLimiterAllow` A/B against the pre-refactor implementation in the same process, 256 keys, `-cpu=1,4,8`): old 101 / 151 / 190 ns, new 115 / 50 / 29 ns — about 14ns worse on a single core (the `sync.Map` cost), 3.0x at 4 cores and **6.5x** at 8 cores, still improving with more cores.

**3. One less database round trip on the inbound path (`store.MemberWithConversation`)**

- **Problem**: chat / edit / delivered all have to check membership first and conversation attributes second (system channel / mute-all / direct chat), which used to be a `MemberOf` + `ByID` pair of point lookups. `delivered` fires **per message per reader**, so every receiver paid an extra round trip for every message.
- **Change**: new `ConversationStore.MemberWithConversation` fetches the member row plus the conversation locator fields (type / name / mute_all / owner_id / e2ee_enabled, **without** avatar or announcement) in a single `conversation_members JOIN conversations`; `memberForFrame` now returns `(member, conversation, ok)` and the three inbound paths plus `requireMember` all go through it. Only locator fields are filled in, so callers cannot `Save` that row back.
- **Benchmark** (`tests/integration/perf_bench_test.go`, `-tags integration`, real MySQL 8.0.19, 200-member group): two lookups 5.02ms / 218 allocs → one JOIN 1.97ms / 111 allocs, **2.55x** (the absolute numbers include local MySQL + GORM overhead; the ratio is the result. A temporary local instance measured a lower ratio, about 1.76x).
- **Verification**: all 17 `tests/integration` cases pass (including `TestFullChatFlow`, `TestGroupAdminAndMute`, `TestMessageEditReactionSearch`, `TestUnreadReadAndDeleteFlow`), covering the chat / edit / mute-all / delivery-receipt paths.

**Regression guards**

- `BenchmarkParseToken` / `BenchmarkParseTokenViaLib` (`internal/middleware/jwt_fast_test.go`)
- `BenchmarkLimiterAllow` with its `same-key` / `distinct-keys` sub-benchmarks (`internal/middleware/limiter_bench_test.go`; run with `-cpu=1,4,8` to catch a return to global serialization)
- `BenchmarkMemberLookup` (`tests/integration/perf_bench_test.go`, requires real MySQL)
- Security-side tests were extended alongside: `TestParseTokenFastPathIsApplicable` (fails and points at the constant if the canonical header ever changes), `TestParseTokenFastPathMatchesLib` (fast/slow differential), `TestParseTokenFastPathRejects` (empty token / wrong segment count / tampered payload / `alg:none` / expired / missing `uid`·`tv`·`exp` / `nbf` in the future / wrong secret / empty secret), `TestParseTokenFallsBackForNonCanonicalHeader`; the limiter keeps "evict oldest first", "table stays bounded" and "concurrency admits exactly the burst".
**Not done (intentionally)**: The `metrics` per-request `RWMutex`, the `Logger` middleware's `slog` attribute slice and `ws.Dispatch`'s `json.Unmarshal` could all be squeezed further, but each costs on the order of 100ns — negligible next to a database round trip, and not worth the diff surface. They stay untouched until a real CPU profile points at them.

### 14.9 Backend request-plane fixed overhead (2026-12-28)

Of the three items §14.8 left on the table, the per-request `RWMutex` in `metrics` and the `slog` attribute slice in `Logger` are handled in this round. The trigger was measuring the **complete middleware chain with no business handler** (`BenchmarkPlaneFull`): even an empty handler costs 29 allocs / 1.7 KB, and the CPU profile put `Logger` and `RequestID` at the top — they do not scale with traffic volume, but they multiply by QPS into a fixed cost. Zero contract changes, zero migrations; each part reverts on its own with `git revert`.

**1. Logger: `slog.Attr` + `LogAttrs`, dropping the `[]any` boxing and the second slice (`middleware/logger.go`)**

- **Problem**: `attrs := []any{...}` allocated once per request, and putting `request_id` first via `append([]any{"request_id", id}, attrs...)` copied the whole slice again; numbers were boxed into `any` and then converted back to `Attr` by `slog.Log`.
- **Change**: a stack `[10]slog.Attr` plus `slog.Default().LogAttrs` — one assembly, no extra slice. Fields, order, level selection and the slow-request flag are byte-identical (new `TestLoggerAttrsOrderAndFields` locks the fields and their order, `TestLoggerWithoutRequestID` locks "no empty field when there is no request id").
- **Benchmark** (`BenchmarkLoggerAttrs` vs `BenchmarkLoggerAnyArgs`): 4.9–5.3 µs / 656 B / 3 allocs → 2.8–3.1 µs / 80 B / 1 alloc, **about 1.6–1.75x**.

**2. Metrics counter tables lose the global lock (`metrics/metrics.go`)**

- **Problem**: `ObserveHTTP` and `ObserveHTTPLatency` each took an `RWMutex.RLock` per request, and both contended with `/api/metrics` rendering — the same shape §14.8 already fixed in the limiter table.
- **Change**: `httpCounts` / `latencies` became `sync.Map`, so the read path is just `Load` plus an atomic increment; `insertMu` only guards "create the first series" (once per series per process), and the atomic `latencySeries` counter keeps the 512-series cap and the dropped semantics (over the cap new series are dropped and counted, never randomly evicted). Rendering collects keys with `Range` and sorts; the output is unchanged.
- **Benchmark** (`BenchmarkObserveHTTPLatency` vs `BenchmarkObserveHTTPLatencyLegacy`, `RunParallel`): at `-cpu=4` 202–212 ns → 132–163 ns, **about 1.4x**; single-core is flat (the `sync.Map` read-path advantage only shows across cores).

**Overall** (`BenchmarkPlaneFull`, empty handler + full middleware chain): 29 allocs / 1738 B → 24 allocs / 1498 B. `slog` text formatting in `Logger` is still the largest remaining piece (about a third of the request plane); squeezing further means replacing the handler, which is out of scope here.

**Tried and reverted: batching the RequestID random bytes (`middleware/requestid.go` unchanged)**

RequestID is also a major cost in the request plane (about 16% in the profile). Two batching variants were tried and neither paid off:

- **Shared buffer + mutex** (one `crypto/rand.Read` of 512 bytes sliced into 32 IDs): 365–397 ns → 178–224 ns single-core looked like 2x, but under `RunParallel` it was 293 ns at 4 cores and 343 ns at 8 cores — slower than per-call generation (140 ns / 101 ns). The global lock serialized parallel requests; a net regression.
- **`sync.Pool` chunks** (a small 128-byte handful per goroutine, no global lock): 311–316 ns vs 375–390 ns single-core (about 1.2x), 116–153 ns vs 120–138 ns at 4 cores (a wash), plus one extra heap allocation.

Conclusion: since Go 1.24 `crypto/rand` is an in-process DRBG (100–400 ns per call, scaling with cores), so batching only wins by removing its lock — and any shared buffer puts that lock back somewhere else. Keep per-request `crypto/rand.Read`, and add only a concurrency-uniqueness case (`TestNewRequestIDConcurrent`).

**Regression guards**

- `BenchmarkPlaneFull` / `BenchmarkPlaneNoLogger` (`internal/middleware/plane_bench_test.go`): full-chain fixed overhead (empty handler + complete middleware chain)
- `BenchmarkLoggerAttrs` / `BenchmarkLoggerAnyArgs` (`internal/middleware/plane_bench_test.go`)
- `BenchmarkObserveHTTPLatency` / `BenchmarkObserveHTTPLatencyLegacy` (`internal/metrics/observe_bench_test.go`; run with `-cpu=1,4` to catch a return to global serialization)
- Semantic guards: `TestLoggerAttrsOrderAndFields` / `TestLoggerWithoutRequestID`, `TestNewRequestIDConcurrent` (16 goroutines × 200 IDs, no duplicates and no race under `-race`); the metrics side keeps its existing cases (series cap, no lost counts under concurrency, render ordering and format).

**Still not done (intentionally)**: `ws.Dispatch`'s `json.Unmarshal` and the `Header().Set` canonicalization scan in `SecurityHeaders` (about 8% of the request plane in the profile, but writing the header map directly would cost the security headers their readability and testability) — they wait until a real CPU profile points at them.

### 14.10 Stage 3: admin tabs split (2026-12-29)

`AdminView.vue` 4,176 lines → **3,283 lines** (this batch extracts the self-contained panels; `users` / `updates` follow in the next batch):

- **Four panels extracted** (each owns its state, loading, column definitions and scoped styles; the parent mounts them with `v-if` per tab and each loads itself in `onMounted`):
  - `AdminInvitesPanel.vue` (invite codes: batch create / disable-enable / copy / expiry and exhaustion)
  - `AdminAuditsPanel.vue` (audit log: pagination + readable action names; `defineExpose({ reload })` lets the parent refresh after writes)
  - `AdminPluginsPanel.vue` (user plugin rollup: global disable / force uninstall)
  - `AdminServerPluginsPanel.vue` (server plugins: manifest + wasm install / toggle / remove)
- **Parent-child wiring is down to two events plus one count**: panels emit `count` (the "N items" tag in the panel header) and `written` (parent refreshes stats + audit reload). `switchTab` now only handles settings / updates, which still share `updateStatus` and the polling loop with the parent and move in the next batch.
- **`confirmDialog` lifted to `views/admin/confirmDialog.ts`**: it used to live only inside `AdminView`; after the split `AdminPluginsPanel` and role changes share one implementation.
- **46 dead CSS rules removed** (~240 lines): leftovers from the `AdminSettingsPanel` extraction (`.mc-settings__textarea`, `.mc-ops__*`, `.mail-template-*`, `.settings-skeleton`) plus the rules that moved with the panels (`.mc-invites__*`, `.mc-serverplugins__*`). The parent's scoped styles could never reach into child components, so these rules were already inert before the split.
- **Behaviour kept**: each panel still fetches only when its tab is entered (same lazy loading as the old `switchTab`); the only difference is that re-entering a tab resets it to page 1 with cleared filters, because panels unmount with `v-if` — matching the existing `AdminGroupsPanel` precedent.
- **Verification**: `vue-tsc --build`, `oxlint` / `eslint` clean, `vite build` passes, Vitest 46 files / 433 cases pass.
- **Still inline**: `users` (table + filters + detail/ban dialogs + role change / password reset) and `updates` (online update + GitHub config + boot autostart).


### 14.11 AI PR review and CI speedups (2026-12-30)

- **Background**: PR merge latency was dominated by two paths — the `后端（Go）` job (about 5m20s) and Gatekeeper model reasoning in AI PR Review (2-4 minutes, worse on fix pushes) — plus `Auto Merge` waiting for the review to finish before being scheduled.
- **Go CI cache fix**: `actions/setup-go` in the `server` job and `release.yml` now sets `cache-dependency-path: server/go.sum` (the repo root has no go.sum, so every run reported `Restore cache failed` and started cold; measured `go vet` 87s→19s and the backend job about 5m20s→3m30s); MySQL health-interval 5s→2s.
- **Incremental review**: when the previous structured review passed (both `Gatekeeper` and `gatekeeper` checks on the recorded head are success) and the head changed, `GATEKEEPER_INCREMENTAL=true` reviews only previous head..current head; previous critical findings, execution errors or cancelled runs still get a full review. Retry decisions now use `verdict` from `--json` (missing or `UNKNOWN` only), so a concrete verdict with a degradation note no longer burns tokens on retries.
- **Risk-tiered reasoning**: `reasoning_effort` is chosen from a job-level path list — paths hitting `GATEKEEPER_DEEP_REVIEW_PATHS` or extra security paths (`.github/**`, `agentd/**`, `web/src/optional/**`, `.gatekeeper.yml`, `docs/collaboration/代码审查技能.md`) keep full reasoning (`low` + the second deep-review pass); all other PRs (UI components / website / docs / dev scripts, etc.) disable thinking (`none`) and run a single main pass. If the fast tier produces no valid verdict it retries immediately with `low` without consuming a retry attempt; deterministic security/dependency scans and 3-vote critical verification are unchanged.
- **Gatekeeper install and merge**: a default-branch `cache-warm.yml` workflow (weekly Monday schedule + manual dispatch) warms the private-PyPI wheelhouse into actions/cache; PR reviews restore it and install locally with `--no-index --find-links` (about 26s→4s per run). The `Auto Merge` job drops `needs: review` and runs in parallel, arming native auto-merge as soon as the PR event fires (actual merging is still governed by the required checks), so it Squashes 3-4 seconds after the last required check finishes.
- **See also**: `docs/ops/运维手册.md` §9.

### 14.12 Frontend kernel hardening and local cache (2026-12-30)

Phases 1/2 put the structure and layering of the frontend kernel (`web/src/core`) in place; this round handles correctness on boundary inputs and repeated overhead in the kernel — zero contract / migration changes, each file independently `git revert`-able.

**1. Caller cancellation semantics (`core/network/http.ts`)**

- **Problem**: the `fetch` catch branch of `request()` translated every `AbortError` into "request timed out" (`ApiError(0, ...)`), so a caller-supplied `AbortSignal` (video metadata probe timeout, component unmount abandoning a request) never surfaced as `AbortError` and the "gave up vs. failed retry" check broke. `rawFetch()` spread `{ ...init, headers, signal: ctrl.signal }`, overwriting the caller's `signal` entirely so cancellation had no effect.
- **Fix**: `request()` checks `opts.signal?.aborted` first in the catch branch and rethrows `AbortError`; `rawFetch()` reads `init.signal`, rejects immediately if pre-aborted, forwards an in-flight abort to the internal `AbortController`, prioritizes `AbortError` in the catch and 401 branches, and removes the caller listener in `finally`.

**2. Upload network errors and listener cleanup (`core/network/upload/`)**

- **`putToPresigned()`**: previously a bare `fetch` with no retry, so a network failure leaked the raw English `TypeError: Failed to fetch` into the upload card; now reuses `withUploadRetry` (same backoff retry as POST direct upload, retrying only network-layer errors) and translates the exhausted error into the `upload.directNetworkFailed` message, passing `AbortError` through.
- **`confirmUpload()`**: a network failure now becomes the readable `upload.confirmFailed` message instead of exposing an English `TypeError`.
- **`uploadWithProgress()`**: a `settle()` helper guarantees a single settle and removes the abort listener from `signal`, so finished / cancelled XHRs leave no callbacks behind (a shared signal in a retry chain would otherwise fire them again).

**3. Late IndexedDB open results (`core/storage/idb.ts`)**

- **Problem**: if `onsuccess` still arrived after `onblocked` / `onerror` had already settled the promise to `null`, the old code set `db.onversionchange` and left the connection unowned — the caller never receives it and it is never closed.
- **Fix**: a `failed` flag makes a late `onsuccess` close the db immediately and return without registering `onversionchange`. Failures are still not cached (retried on the next call) and `onversionchange` still closes the db proactively.

**4. WS channel lifecycle (`core/network/ws.ts`)**

- **`visibilitychange` listener attached/detached with the connection**: the old constructor registered an anonymous listener on `document` and never removed it — recreated `WsChannel` instances (logout/login, new test instances) accumulated old closures. It is now a named `onVisibilityChange` field, attached in `connect()` and removed in `onclose` / `disconnect()`.
- **Heartbeat unified in `sendPing()`**: the heartbeat timer and the foreground ping share one implementation; the pong timeout captures the current `socket` and only closes it if it is still the active connection, so it cannot close a newly reconnected socket; a pending timeout is cleared before being re-armed.

**5. Local cache skips repeated parsing (`core/storage/boundedCache.ts`)**

- **Problem**: voice durations and waveform peaks are stored per URL in localStorage (up to 200 entries each), and every `readBoundedEntry()` called `readBoundedMap()` to `JSON.parse` the whole map; re-entering a conversation or re-rendering the list re-parsed it, and `writeBoundedEntry()` also did a full parse before serializing.
- **Fix**: a parsed mirror `{ raw, map }` is kept per `storageKey`; each read only compares the raw `localStorage.getItem` string (changed — another tab wrote, tests cleared — triggers a re-parse); writes mutate a shallow copy and only update the mirror after `setItem` succeeds (a throwing `setItem` cannot pollute memory); `readBoundedMap()` returns a copy so caller mutations cannot affect the cache. Semantics stay identical: write refreshes order, over-limit evicts the earliest entry, corrupt / private mode / quota failures silently degrade.

**Verification and regression guards**

- New / expanded cases: `http.test.ts` (in-flight cancel / pre-abort / rawFetch cancel / listener cleanup), `upload/index.test.ts` (PUT network-failure retry success / exhausted message / abort listener cleanup), `idb.test.ts` (late `onsuccess` after `onblocked` closes the db), `ws.reconnect.test.ts` (`visibilitychange` attach/detach), `boundedCache.test.ts` (external-change detection / copy isolation / private-mode isolation).
- `npm test` 48 files / 459 cases, `npm run type-check`, `oxlint` / `eslint`, `npm run check:contracts`, `npm run build`, `node scripts/check-layers.mjs` all green; `contracts/` fingerprints unchanged.

### 14.13 WS connection recovery and E2EE decrypt hot path (2026-12-30)

This round optimizes connection recovery latency and repeated E2EE decrypt overhead — zero contract / migration changes, independently revertible.

**1. Handshake timeout (`core/network/ws.ts`)**

- **Problem**: the heartbeat only started after `onopen`; a socket stuck in `CONNECTING` (a proxy silently dropping packets, a middlebox swallowing the handshake) triggered neither `onclose` nor any timeout, so the channel hung in "connecting" forever while `connect()` returned early because `readyState === CONNECTING` and never rebuilt the socket.
- **Fix**: a 10s `CONNECT_TIMEOUT` is armed after `connect()`; on expiry it closes only that `ws` if it is still the current socket, firing `onclose` into the existing handshake-failure counter and reconnect path; `onopen` / `onclose` / `disconnect()` clear the timer.

**2. Immediate reconnect (`core/network/ws.ts`)**

- **Problem**: after going offline or returning from background, reconnect waited for the remaining full-jitter backoff (up to 30s), longer still because background-tab timers are throttled. The `visibilitychange` listener was also removed on every `onclose` and only re-added on the next `connect()`, so recovery events were missed during the automatic reconnect cycle.
- **Fix**: `onOnline` / `onVisibilityChange` call `reconnectNow()` when the connection is down — clearing the pending backoff timer, resetting `reconnectDelay`, and calling `connect()` immediately; when the socket is still OPEN they send a probe ping instead. Both listeners are attached in `connect()` and removed only on an explicit `disconnect()`, staying mounted through the reconnect cycle (the same function reference is reused, so repeated `add` calls do not accumulate).

**3. E2EE envelope decoded once (`optional/e2ee/message.ts`, `stores/e2ee.ts`)**

- **Problem**: `envelopeKeyId()` fully base64url-decoded the whole `enc2.` ciphertext (tens of KB for long messages) just to read the 4-byte keyId in the header; `decryptContent()` then re-decoded the whole envelope for every candidate key in the retry loop — the same ciphertext was decoded N+1 times along "keyId lookup + multiple historical-key fallbacks".
- **Fix**: new `parseEnvelope()` decodes once and exposes a `{ version, keyId, nonce, ciphertext }` view, and `decryptParsed()` decrypts directly from it; `decryptContent()` composes the two to keep its signature. `envelopeKeyId()` now decodes only the first 8 base64url characters (6 bytes = version + keyId + 1 nonce byte) and checks the minimum length, leaving the rest of the body validation to `parseEnvelope`. `stores/e2ee.ts` `decrypt()` parses once before the retry loop and reuses that view across candidate keys.

**4. Key loading outside decrypt slots + candidate list cache (`stores/e2ee.ts`)**

- **Problem**: the old `decrypt()` acquired one of the 16 concurrency slots before `prepareDecryptKeys()` (which may issue `ensureKey` / `fetchConvInfo` network requests). Opening a conversation with 30-100 ciphertext messages could therefore fill all 16 slots with tasks waiting on the same key fetch, leaving even priority realtime messages unable to enter until the network returned; and every message re-sorted the key ring and rebuilt the dedupe Set.
- **Fix**: prepare candidate keys before taking a slot (the existing `ensureKey` / `fetchConvInfo` flight merges concurrent requests so messages still share one fetch), then acquire a slot only for the pure Web Crypto decrypt. Candidate lists are cached per `convId + (enc2 keyId | null)` in `candidateCache`, cleared on key mutations (`rememberKeyVersion` / `forgetKey` / successful legacy CK attach / `resetRuntime`); `attachLegacyKey()` returns early when a legacy CK is already attached for that conversation, avoiding repeated X25519 ECDH on TTL-refreshed `refreshEnabled`.
- **Invariants**: candidate order stays "requested keyId → current CK → historical keyIds descending → legacy wrapped CK fallback"; all candidates failing remains a deterministic failure that lands the placeholder; missing keys still use the short `[100, 250, 450, 650]ms` backoff retry and stay cancellable by logout / caller signal; `resetRuntime` still discards in-flight results.

**Verification and regression guards**

- `ws.reconnect.test.ts` adds: 10s handshake timeout closing the CONNECTING socket and reconnecting, immediate reconnect on `online`, immediate reconnect on foreground, and listener attach/detach covering `online`; `crypto.test.ts` adds: `parseEnvelope` + `decryptParsed` candidate attempts, and the long-ciphertext `envelopeKeyId` fast path matching full parse.
- `npm test` 48 files / 463 cases, `npm run type-check`, `oxlint` / `eslint` all green; `contracts/` fingerprints unchanged.

### 14.14 Frontend kernel upload hardening and dependency injection (2026-12-31)

No contract / migration changes; revertable on its own. This round fixes the upload layer's timeout and cancellation gaps and closes the kernel's reverse dependency on app-layer modules.

**1. Upload timeouts (`core/network/upload/xhr.ts`, `presign.ts`)**

- **Problem**: `uploadWithProgress` never set `xhr.timeout`, so `ontimeout` was dead code; `putToPresigned`'s bare `fetch` had no timeout either. A half-open connection left the upload card stuck in "uploading"; XHR timeout / network messages were hard-coded Chinese.
- **Fix**: add `DEFAULT_UPLOAD_TIMEOUT = 300_000` (overridable via `options.timeout`) and set `xhr.timeout` to 300s by default; `putToPresigned` builds its own `AbortController` in `putWithTimeout`, maps timeouts to `UploadNetworkError`, and lets `withUploadRetry` retry 3 times, still ending with the actionable `upload.directNetworkFailed` message. Timeout / network messages go through injected `translate('upload.timeout' | 'upload.networkFailed')` (zh-CN and en-US added).

**2. Cancellation reaches presign / confirm (`presign.ts`, `tracked.ts`)**

- `requestPresign` / `confirmUpload` take `signal?: AbortSignal`; `tracked.ts` passes the current upload's `controller.signal`, so cancelling aborts in-flight presign and confirm requests and propagates `AbortError`.
- `tracked.ts` rethrows `AbortError` and `ApiError(401)` directly instead of swallowing cancellation / expired login as "direct upload failed" and falling back to relay; `putToPresigned` does not retry after cancellation.

**3. Unified HTTP exit (`presign.ts`, `task.ts`, `http.ts`)**

- `requestPresign` / `confirmUpload` now use `rawFetch` from `http.ts`: device headers (`CLIENT_HEADERS`), Bearer, 15s timeout and 401 clearing login state + redirect, with no hand-written auth headers.
- `http.upload` (used only by `mediaApi.upload`) moves down into the upload layer as `uploadForm` (`core/network/upload/tracked.ts`), leaving `http.ts` as pure REST transport; the upload layer reads the token from `http.ts` directly, removing `setAuthTokenProvider` and the `http ↔ upload` cycle.

**4. Kernel dependency injection and layer gate (`upload/deps.ts`, `main.ts`, `scripts/check-layers.mjs`)**

- **Problem**: `tracked.ts` statically imported `@/stores/site`, `@/i18n` and `@/composables/uploadCache`, and `presign.ts` imported `@/i18n`; `stores/site → endpoints → http → upload → tracked → stores/site` formed a cycle and the kernel could not be tested without app-layer mocks.
- **Fix**: new `core/network/upload/deps.ts` (`configureUploadDeps` / `uploadDeps`) injects three app capabilities: `relayFallback` (site relay switch, conservative false), `translate` (messages, Chinese fallback matching zh-CN) and `cacheBlob` (local Blob cache after upload). `main.ts` wires the real implementations after `app.use(pinia/i18n)`; `core/` no longer statically imports any stores / composables / i18n.
- **Gate**: `scripts/check-layers.mjs` now also rejects static imports of app-layer modules (`stores / composables / i18n / components / views / features / router`) from `core/` (relative paths resolved, `import type` and tests exempt), enforced in the frontend CI job.

**Verification and regression guards**

- `upload/index.test.ts` drops the i18n / stores / uploadCache mocks and adds 9 cases: default / custom XHR timeout, POST timeout retry, PUT timeout retry, PUT cancel without retry, presign / confirm cancellation propagation, presign device headers, and unified 401 handling.
- `npm test` 48 files / 472 cases, `npm run type-check`, `oxlint` / `eslint`, `npm run check:contracts`, `npm run build`, `node scripts/check-layers.mjs` all green; `contracts/` fingerprints unchanged.

### 14.15 Frontend kernel concurrency and hot-path hardening (2026-12-31)

No contract / migration changes; revertable on its own. This round handles two kernel hot-path issues: concurrent network state and reactive writes in the upload card.

**1. Single-flight concurrent 401s (`core/network/http.ts`)**

- **Problem**: when a token expires, several first-screen requests / polls receive 401 at the same time; the old code ran `setToken('')`, the `unauthorizedHandler` callback (resetting Pinia login state) and `location.href` once per 401, triggering duplicate logout and navigation.
- **Fix**: add a single-flight `handleUnauthorized()` shared by `request()` and `rawFetch()`: after setting `unauthorizedHandled` it clears the token, invokes the callback and redirects only once. Clearing the token does not reset the flag; writing a non-empty token (`setToken(token)`) resets it so the next expired session is handled normally. Concurrent 401s still each throw `ApiError(401)`.

**2. WS reconnect vs explicit disconnect race (`core/network/ws.ts`)**

- **Problem**: `onclose` unconditionally called `scheduleReconnect()` after `onHandshakeFailThreshold()`; if the business callback called `disconnect()` synchronously (probe concluded the session was kicked / logged out), a reconnect timer was still scheduled, and the timer callback did not check `closedByUser` either.
- **Fix**: schedule only when `!closedByUser` after the threshold callback; both the `scheduleReconnect()` entry and the timer callback check `closedByUser`.

**3. Upload progress throttling (`core/network/upload/tracked.ts`)**

- **Problem**: progress events fire roughly every 50ms and `applyProgress` wrote reactive `task.loaded` / `task.percent` on every event, re-rendering the upload card throughout the upload; late progress events after cancel / completion were also written.
- **Fix**: deduplicate by integer percent — keep only the first write within a percent (the initial `loaded=0` is exempt) and ignore events outside the `uploading` state; the transferred-byte readout now advances once per 1%.

**Verification and regression guards**

- `http.test.ts` adds concurrent 401 single-flight (one callback / one redirect, each request still throws 401) and reset after re-login; `ws.reconnect.test.ts` adds no reconnect after the threshold callback calls `disconnect()` synchronously; `upload/index.test.ts` adds the progress throttling case.
- `npm test` 48 files / 476 cases, `npm run type-check`, `oxlint` / `eslint`, `npm run check:contracts`, `npm run build`, `node scripts/check-layers.mjs` all green; `contracts/` fingerprints unchanged.

### 14.16 Frontend layering cleanup: REST use-case registry moved out of the kernel (2026-12-31)

No behavior or contract change — pure directory move plus a stricter layering gate.

**Background**: `web/src/core` treated "technical primitives" as "kernel" and accumulated plenty of non-kernel content (endpoints 1,144 lines, upload 823, storage 209, codec 125). This first phase moves the REST use-case registry into a dedicated API layer `api/`; the kernel keeps only transport primitives.

**1. endpoints → `web/src/api/`**

- 10 source files (`index/types/paths/auth/user/chat/agent/plugin/admin/site`) plus `paths.test.ts` were moved with `git mv` to `web/src/api/`; internal `../http` imports now use `@/core/network/http`; `chat.ts` keeps `uploadForm` from `@/core/network/upload` for now (moves to `api/upload` with the upload layer in the next phase).
- 38 business files (stores / composables / components / views / tests) only switch `@/core/network/endpoints` to `@/api`, with no call-site changes; the `vi.mock('../http')` in `paths.test.ts` now targets `@/core/network/http`.

**2. Stricter layering gate (`scripts/check-layers.mjs`)**

- Switched from a blacklist (core must not import app layers / optional) to the allowlist `LAYER_RULES`:
  - `core/` may only statically depend on `core/`, `types/` and third-party packages (relative paths resolving outside src such as `../../../package.json` are allowed);
  - `api/` may only statically depend on `api/`, `core/`, `types/` and third-party packages;
  - `optional/` must not be statically imported by core / api; other directories importing optional still go through the `ALLOW` registry (currently only `stores/e2ee.ts`).
- Probe verification: `core/__probe_core.ts` importing `@/api`, and `api/__probe_api.ts` importing `@/stores/auth` or `@/optional/e2ee/message` were all rejected (exit 1); the gate passes again after removing the probes.

**Verification and regression guards**

- `web`: `npm test` 48 files / 476 cases, `npm run type-check`, `oxlint` / `eslint`, `npm run check:contracts`, `npm run build` (gzip 387.8 KB, unchanged from before), `node scripts/check-layers.mjs` all green.
- `docs/frontend/前端技术方案.md` (directory tree / layering rules / registry location), `CHANGELOG.md` and the website mirrors are updated in the same commit.

### 14.17 Frontend layering cleanup: upload layer moved into the API layer (2026-12-31)

No behavior or contract change — a pure directory move.

**Background**: media upload is an extension capability (not part of the minimal chat loop) yet occupied the largest single block of the kernel (823 lines). With the `api/` layer established in §14.16, upload orchestration naturally belongs there: it consumes `rawFetch` / `http` from `core/network/http` and needs app capabilities (site relay switch, messages, local Blob cache) injected.

**1. `core/network/upload/` → `web/src/api/upload/`**

- 9 files (`deps/env/index/index.test/presign/retry/task/tracked/xhr`) moved with `git mv`; internal `../http` imports now use `@/core/network/http`, other relative imports unchanged.
- Three call sites: `api/chat.ts` (`uploadForm`), `components/chat/UploadProgressStack.vue` (cards plus cancel/retry), and `main.ts` (`configureUploadDeps`, now `./api/upload`).
- `chat.ts` now imports `uploadForm` from `@/api/upload`, clearing the cross-layer import left over from the previous phase.

**2. Layering gate needs no change**

- `api/upload` only depends on `api/`, `core/` (`http`), `types/` and a third-party package (`reactive` from `vue`), which already fits the `LAYER_RULES` allowlist; `node scripts/check-layers.mjs` passes as-is.
- `core/network/` now holds only `http.ts` / `ws.ts` / `uuid.ts` / `safeRedirect.ts` (593 lines) with no business orchestration left; `core/` as a whole is 9 files / 982 lines (including `codec/bytes.ts` 125 lines and `storage/` 209 lines still to be demoted in the next phase).

**Verification and regression guards**

- `web`: `npm test` 48 files / 476 cases (same count; upload specs now live in `api/upload/index.test.ts`), `npm run type-check`, `oxlint` / `eslint`, `npm run check:contracts`, `npm run build` (gzip 387.8 KB, unchanged), `node scripts/check-layers.mjs` all green.
- `docs/frontend/前端技术方案.md` (directory tree / injection point path / spec list), `CHANGELOG.md` and the website mirrors are updated in the same commit. Next phase: `core/storage` → `lib/storage`, `core/codec/bytes.ts` → `optional/e2ee`.

### 14.18 Frontend layering cleanup: cache primitives and byte helpers demoted (2026-12-31)

No behavior or contract change — a pure directory move.

**Background**: the last two pieces of `core/` that are not part of the minimal chat loop — local cache primitives (`storage/`, 209 lines) and zero-dependency byte helpers (`codec/bytes.ts`, 125 lines). The former is used only by app layers (voice waveform/duration caches, upload cache, video poster cache, message index cache) and ended up in `core/` out of inertia; the latter is used only by E2EE and belongs there.

**1. `core/storage/` → `web/src/lib/storage/`**

- 4 files (`idb.ts` / `boundedCache.ts` plus their two tests) moved with `git mv` into the new `web/src/lib/storage/`; 5 call sites (`components/chat/VoiceMessage.vue`, `voiceWaveform.ts`, `composables/uploadCache.ts`, `videoPosterCache.ts`, `stores/messageCache.ts`) now import `@/lib/storage/*`.
- `lib/` is positioned as app-layer shared infrastructure, outside the `core/` / `api/` allowlist, so `check-layers.mjs` blocks core / api from importing it without any script change.

**2. `core/codec/bytes.ts` → `web/src/optional/e2ee/bytes.ts`**

- After `git mv`, `optional/e2ee/{conversation,identity,message,crypto.test}.ts` import `./bytes`; `stores/e2ee.ts` and `stores/e2ee.test.ts` import `@/optional/e2ee/bytes` (`stores/e2ee.ts` is already in the `ALLOW` table; only its comment was extended to mention the byte helpers).
- `core/` now holds only `network/{http,ws,uuid,safeRedirect}` and `message/{envelope,agentEnvelope}`: 6 non-test files, ~648 lines.

**Verification and regression guards**

- `web`: `npm test` 48 files / 476 cases, `npm run type-check`, `oxlint` / `eslint`, `npm run check:contracts`, `npm run build` (gzip 387.8 KB, unchanged), `node scripts/check-layers.mjs` all green.
- `docs/frontend/前端技术方案.md` (directory tree / layering table / cache and spec paths), `CHANGELOG.md` and the website mirrors are updated in the same commit.

### 14.19 Frontend layering cleanup: http transport layer de-businessified (2026-12-31)

No behavior change; `core/network/http.ts` only does transport now.

**Background**: the top of `http.ts` mixed three pieces of client-environment logic — UA parsing (`detectClientType`), the `localStorage` device ID (`getDeviceId`) and reading the version from `package.json`. They have nothing to do with sending requests / auth / timeouts / error normalization, and they made the kernel depend on the browser environment and build config. Following the upload layer's `deps.ts` injection pattern, they now live in the app layer.

**1. New file `web/src/lib/clientIdentity.ts`**

- Migrated `detectClientType(ua?)`, `getDeviceId()` (`mc_device_id` read/write with a private-mode fallback to an empty string), `CLIENT_IDENTITY` (`platform: 'web'` / `clientType` / `appVersion`) and `clientRequestHeaders(identity?)` (builds the four `X-Client-*` headers).
- `detectClientType` accepts an explicit UA string for testing; it defaults to `navigator.userAgent`.

**2. `http.ts` header injection**

- Removed the UA parsing / device ID / version imports; added `configureHttpDeps({ clientHeaders })`, which shallow-copies the headers into a module variable that `request()` and `rawFetch()` spread as `...clientHeaders`. Without injection it is an empty object (unit tests / old callers send no such headers). `keepalivePost` is unchanged (Bearer only).
- `main.ts` calls `configureHttpDeps({ clientHeaders: clientRequestHeaders() })` before `app.use(pinia)`, so the first requests triggered by router guards already carry the identity headers.
- `stores/ws.ts` imports `CLIENT_IDENTITY` from `@/lib/clientIdentity`; the WS handshake query params are unchanged.

**Verification and regression guards**

- New `lib/clientIdentity.test.ts` (7 cases): `detectClientType` for mainstream browsers × OS plus empty UA / unknown browser; `getDeviceId` persistence and localStorage fallback; `CLIENT_IDENTITY` version from `package.json`, the four header fields, and custom identity override.
- `http.test.ts` adds 3 injection cases (no `X-Client-*` without injection, `request()` and `rawFetch()` share injected headers, copied on injection); the "presign carries device headers" case in `api/upload/index.test.ts` now injects headers explicitly before asserting.
- `web`: `npm test` 49 files / 486 cases, `npm run type-check`, `oxlint` / `eslint`, `npm run check:contracts`, `npm run build` (gzip 388.6 KB), `node scripts/check-layers.mjs` all green; `check-layers` needs no change (`lib/` was already outside the kernel allowlist).
- `docs/frontend/前端技术方案.md`, `CHANGELOG.md` and the website mirrors are updated in the same commit.

### 14.20 App-layer dependency cleanup and backend layering gate (2026-12-31)

**Survey findings**: the frontend had 4 reverse imports from `stores / composables` to `components` (`conversations.ts`, `ws.ts`, `usePluginHost.ts` importing `MessagePlugin` from `components/ui/feedback`; `conversations.ts` importing the pure `components/chat/messageRules` logic); all other cross-layer directions follow "app → API → kernel". On the Go side the package graph already satisfies "no cross-domain `api/*` imports", "`service` has no Gin / transport dependency", "`store` has no HTTP semantics or business-layer dependency" and "`model` is a leaf", but those were documented in the README only, with no CI gate.

**1. Frontend: narrow interface + shared lib break the reverse imports**

- New `web/src/lib/notice.ts` (dependency inversion): `notice.{info,success,warning,error}` go through the handler registered with `setNoticeHandler`; `main.ts` registers `MessagePlugin` from `components/ui/feedback` at startup. `stores/ws.ts`, `stores/conversations.ts` and `composables/usePluginHost.ts` depend on `lib/notice` instead of importing `@/components/ui/feedback`; when no handler is registered the calls are silently ignored (no UI dependency in unit tests).
- `components/chat/messageRules.ts` and its test were `git mv`'d to `web/src/lib/messageRules.ts` (pure functions: recall window / @-mention detection / media type / recall-notice TTL); `stores/conversations.ts` and the chat components/helpers import `@/lib/messageRules`.
- Verification: new `lib/notice.test.ts` (3 cases); `npm test` 50 files / 494 cases, type-check, oxlint / eslint, build (gzip 389.5 KB) and contracts all green.

**2. Frontend gate extension (`scripts/check-layers.mjs`)**

- `LAYER_RULES` gains: `lib/` may only depend on `lib/`, `core/`, `types/`; `stores/` and `composables/` must not import `components`, `views`, `router`, `features`; `components/` must not import `views`, `router`, `features`. Static `optional/` imports remain allowed only via `ALLOW` (`stores/e2ee.ts`); core / api have no exemption.
- Probe verification: `stores` importing `@/components/...`, `composables` importing components, `components` importing views, and `lib` importing stores are all rejected (exit 1); passes again after removing the probes.

**3. Backend layering gate (`scripts/check-layers-server.mjs`)**

- A new Node script scans `server/internal/**/*.go` (skipping `_test.go`, 214 files) against `server/internal/README.md`: `api/<domain>` must not import other api packages; `service` must not depend on Gin / api / router / middleware / ws; `store` must not depend on business layers or `gin` / `net/http`; `model` is a leaf; `httpx` must not depend on business / persistence / assembly layers; `ws` / `middleware` must not depend on `api` / `router`; platform packages (cluster / config / logx / metrics / textutil / version / passhash / bounded / avatar) must not depend on business / assembly layers. `router` is the composition root and is unrestricted.
- Probe verification: `service` importing Gin, `api/chat` importing `api/admin`, and `store` importing `net/http` are all rejected (exit 1).
- Wired into the CI `repo` job (`check-layers-server` step) and the `scripts/pre-push-check.sh` common group; `server/internal/README.md` updates the `ws/` dependency row (adds service / middleware) and records gate rule 7.

### 14.21 Realtime call system: group voice, SFU, quality and call management (2027-01-01)

- **Group voice calls (mesh)**: `call.group.join / leave / offer / answer / cand / relay / invite` uplink and `call.group.state / peer / relay / ended / invite` downlink; one call per group conversation, max 32 members, auto-closed after 60s with one participant; pairwise peer connections with a whole-group relay switch on failure; member quota settled by join duration.
- **SFU relay**: `site.callSfuUrl` (`SFU_URL` fallback) and `internal/sfutoken` — short-lived tokens signed with `JWT_SECRET`, bound to `callId` + user (`call.sfu`), issued on accept / voice→video switch / forced-relay fallback. SFU tuning: no periodic forced keyframes (one on new subscription + forwarded PLI/FIR), camera `contentHint='motion'`, 800 kbps cap at 360P, low-latency RTCP; 10 failed retries exchange `call.diag` to attribute responsibility.
- **Forced relay**: `GET /api/call/config` prefers short-lived voice-gateway TURN credentials cached per user until 5 minutes before expiry (`voicegw` uses fresh short connections and disables HTTP/2 to avoid stuck reused connections), then static TURN, then env TURN; failures return stable reason codes with raw errors only in logs, the client retries silently up to 4 times then falls back to SFU or ends the call with the reason (never direct / P2P).
- **Switching, window, transport**: `call.switch / call.switched` + `call.video-state / call.peer-state` (both cameras off >60s auto voice, either on auto video); screen sharing via `getDisplayMedia` + `replaceTrack`; call window draggable / resizable / standalone Document PiP with persisted geometry; `call.transport` every 3s feeds admin connection details.
- **Quality tiers**: 360P (640×360@24fps, 800 kbps cap, default) / 720P (1280×720@30fps, 1.5 Mbps) / 1080P (1920×1080@30fps, 3 Mbps, admin/owner only); applies to capture constraints and send bitrate caps (prefer `maintain-framerate`) for P2P and SFU; auto mode samples every 4s and upgrades after 2 consecutive passes, downgrades immediately with a 20s cooldown.
- **Quota**: `call_quota` (migrations 0050–0052); voice 300 min / video 60 min per month by default (0 = unlimited), admin/owner exempt, per-user voice override; checks on invite / accept / group join / switch; settlement subtracts `call.usage` / `POST /api/call/usage` seconds; 30/10 minute reminders and a 10-minute countdown for video.
- **Call records & admin management**: answered calls ≥1s write `msgType=call` (`{peerId, mediaType, seconds, callerName}`, sender = caller, `client_msg_id='call'+32 hex`); route display from `getStats()`; admin endpoints `/api/admin/call/{stats,connections,drop,drop-conn}`, `/api/admin/users/:id/call-quota`, `/api/admin/disconnect-all`; `site.mediaDomains` whitelist delivered via `/api/site`; `GET /api/conversations/:id/read-cursors` for offline read-cursor backfill; E2EE escrow upgraded to per-conversation HKDF `v2:` wrapping with `E2EE_MASTER_KEY_PREVIOUS` key ring.

### 14.22 First-screen slimming, render coalescing and registry publishing (2027-01-02)

- **Frontend**: global video preview `VideoPlayer` loaded on demand and `uploadCache` loads IndexedDB only on write (both removed from first-screen preload); typing indicator uses an independent `typingTick`; call window drag/resize coalesced with `requestAnimationFrame` and persisted; `VideoPlayer` auto-probe cancellation no longer produces unhandled rejections; single-video-playback guard skips call `<video>` (`data-call-video`) and both local and remote call previews self-heal playback.
- **Backend resource bounds**: Web Push payload marshaled once per batch; `PushPreview` truncation no longer converts whole bodies to `[]rune`; attachment reference scanning paginates by message ID in batches of 500; `LimiterStore.Stop` reclaims the background sweep goroutine.
- **Images & site**: `.github/workflows/docker-publish.yml` (called by `release.yml` / `prerelease.yml`, also `workflow_dispatch`) publishes multi-arch (`linux/amd64` + `linux/arm64`, cross-compiled via `$BUILDPLATFORM`) backend images to `ghcr.io/modern-day-team/modern-chat-new` (formal tags `vX.Y.Z` / `X.Y.Z` / `X.Y` / `latest`, prerelease `vX.Y.Z-pre.NNN` / `edge`, plus `sha-<short>`); backend only, non-root, port 8080. Website updated to v0.19.0 and added the desktop client `/download/` page (OS/arch detection, speed-test routing between direct GitHub and proxies); nginx uses `^~` locations for `/content/docs/` and `/docs` so doc mirrors are not blocked by sensitive-file regexes.
