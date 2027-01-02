# ModernChat Backend Spec (server/)

> This document is the implementation spec of `docs/architecture/设计文档.md`; on conflict **this document wins** (field names are aligned with the implemented frontend).
>
> **Status: fully implemented (2026-10-24)**. Both ends implement this contract; integration tests run the full chain on real MySQL (register→friends→direct→WS send/receive→idempotency→read→recall→unread→groups→ban kick→plugin install/upgrade/SSRF/global takedown).
> Verify with: `cd server && go test ./... && go test -tags integration ./tests/integration/ -count=1`; frontend `cd web && npm run type-check && npx oxlint . && npx eslint . && npm test && npm run build`.

---

## 1. Target Features

Single-instance Go service, module list:

| Module | Contents |
|---|---|
| Auth | Register / login / forgot / reset password; JWT + `token_version` active revocation; ban & forced logout |
| User | Current profile, nickname/email change, user search |
| Friends | Search & apply / accept / reject / delete; incoming requests list |
| Conversations | Direct chat (idempotent reuse) / group chat (create / search / join / leave), group management (rename / kick / transfer), conversation list (last message + unread) |
| Messages | History cursor pagination, send (WS), recall (default 2 minutes, 0–60 configurable in the admin console), edit within 5 minutes (text only), read receipts, typing, presence, message content search (in-conversation / global) |
| Realtime | WebSocket pipeline (heartbeat, reconnect tolerance, fan-out, presence), Agent streaming frames |
| Calls | One-to-one voice / video calls and group voice calls (mesh, one call per conversation, max 32 members): `call.*` / `call.group.*` signaling relay, STUN / TURN (voice gateway short-lived credentials or static TURN) and SFU room tokens (`internal/sfutoken`, bound to `callId` + user), voice ↔ video switching, screen-share state, connection-detail reporting, call-record messages (`msgType=call`, tap to redial), per-media monthly quotas (`call_quota`, per-user admin override) and admin call management (connection list, single/batch drop) |
| Plugins | Upload / URL install (SSRF protection), enable/disable / uninstall, code serving, global takedown |
| Admin | User pagination, ban / unban / reset password |
| Ops | Health check `/api/health`, liveness/readiness probes `/api/livez` `/api/readyz`, version `/api/version`, structured logs, three rate-limit tiers, one-command upgrade script |

**Interface types**: REST (JSON, prefix `/api`) + WebSocket (`/ws`). File storage is optional — local disk or S3-compatible object storage (images / audio / video / group files / avatars); avatars are cropped to 256px + 64px data URLs by the frontend, decoded and saved through the current Storage server-side with only URLs kept in the DB, falling back to an id-derived color when not uploaded. No third-party dependencies (SMTP / Redis optional).

## 2. Tech Stack & Versions

| Item | Requirement |
|---|---|
| Go | **1.26+** (`go.mod` is `go 1.26.0`, required by the dependency chain) |
| HTTP | `github.com/gin-gonic/gin` v1.10+ |
| WS | `github.com/gorilla/websocket` v1.5+ |
| ORM | `gorm.io/gorm` v1.25+ + `gorm.io/driver/mysql` v1.5+ |
| JWT | `github.com/golang-jwt/jwt/v5` v5.2+, HS256 |
| Password | `internal/passhash`: new passwords use Argon2id (19 MiB / 2 rounds / 1 thread, PHC string in `password_hash VARCHAR(255)`); legacy bcrypt hashes still verify and are upgraded on successful login |
| Rate limit | `golang.org/x/time/rate` (in-memory token buckets) |
| Migrations | Dev: AutoMigrate; prod: `github.com/golang-migrate/migrate/v4` |
| DB | MySQL 8.0.x, utf8mb4 / InnoDB, time columns `DATETIME(3)` |

**Free choices** (preferences, not mandates): logging via stdlib `log/slog` (JSON to stdout); config via `os.Getenv` or a lightweight env library; assertions via `stretchr/testify`. **Do not** import framework suites (go-zero, kratos, etc.) or data-access layers beyond the ORM.

## 3. API Contract

Global conventions:
- JSON fields are **camelCase** (aligned with the frontend `proto.ts`); times are ISO8601 UTC (`2026-10-24T08:30:00.123Z`)
- Error responses are `{"error": "中文消息"}` (see §5); success returns the business body directly, no `{code,data}` envelope
- Everything except auth/register, auth/login, auth/forgot, auth/reset, health requires `Authorization: Bearer <JWT>`

### 3.1 Entity shapes (matching `web/src/types/proto.ts`)

```
User            { id, username, nickname, avatarColor, avatar?, avatarThumb?, email?, role:"user"|"admin",
                  bannedUntil?, banReason? }            // email/banned only returned to self or admin
User summary    { id, username, nickname, avatarColor, avatarThumb?, avatar? }
                  // avatarThumb = 64×64 list thumbnail; legacy empty values fall back to avatar
Conversation    { id, type:1|2|3, name(group name, null for direct), avatar?, peer(direct peer summary, null for group),
                  ownerId, memberCount, lastMessageId, lastMessageAt, lastMessagePreview,
                  lastMessageType, lastReadMessageId, unreadCount, pinned, muted, archived?,
                  muteAll?, mentionUnread, announcement, announcementAt, announcementBy }
                  // type=3 is the system announcement conversation, not shown in the conversation list
                  // lastMessageType: type of the last message; media and recall are replaced with placeholder text by the frontend
                  // (image/audio/sticker/video show the matching placeholder; recall is "recalled" with an empty preview)
ConversationMember { userId, role:"owner"|"admin"|"member", mutedUntil?, joinedAt, user:User summary }
Message         { id, conversationId, senderId, senderKind?:"user"|"agent", senderAgentId?,
                  senderAgentName?, senderAgentAvatarColor?, clientMsgId, msgType, content, isRecalled, recalledAt, editedAt,
                  replyToId?, replyTo?, mentions?, forwarded?, reactions?, adminDeletedAt?, createdAt }
                // senderKind defaults to user; agent messages use senderId=0 and a name/color snapshot
                // recalledAt: server-side recall time (RFC3339); the WS recall broadcast frame carries the same field;
                // the client uses it to keep the recall notice visible for 3 minutes, consistent across refreshes/devices.
                // editedAt: edit time (RFC3339), NULL means never edited; the WS message_update broadcast frame carries the same field.
FriendItem      { id(relation row id), friend:User summary, status:0|1|2, createdAt }
FriendRequestItem { id(request row id), from:User summary, createdAt }
Plugin          { id, name, version, description, permissions:string[], allowedHosts:string[],
                  enabled, globalDisabled, installedBy, createdAt }
Agent           { id, ownerId, name, avatarColor, model, systemPrompt?, enabled,
                  ratePerMin, dailyLimit, maxTokens, createdAt }
AgentBrief      { id, ownerId, name, avatarColor, enabled }   // visible in a conversation; no prompt or quotas
AgentRun        { id, convId, agentId, userId, triggerMessageId,
                  status:"running"|"done"|"failed"|"canceled"|"timeout",
                  lastSeq, error?, messageId?, startedAt, endedAt? }
AgentRunEvent   { seq, kind:"delta"|"tool_call"|"approval"|"error", text?, payload?, createdAt }
AgentAudit      { id, runId, agentId, conversationId, actorId, action, risk, status,
                  prevHash, hash, inputHash, outputHash, detail, createdAt }
AgentApproval   { id, runId, agentId, conversationId, requesterId, tool, risk,
                  status:"pending"|"approved"|"rejected"|"timeout"|"canceled",
                  decidedBy?, createdAt, decidedAt?, expiresAt? }
AgentWorkflow   { id, ownerId, agentId, convId, name, prompt, intervalMinutes, enabled,
                  nextRunAt, lastRunAt?, lastError?, createdAt }
VersionInfo     { version, commit, buildTime }
SearchHit       { messageId, conversationId, convType, convName, senderId, senderNickname, msgType, content, createdAt }
AdminPluginRow  { name, version, installCount, enabledCount, globalDisabled, createdAt }  // aggregated by name
```

### 3.2 REST details

| Method & path | Body / query | Success response |
|---|---|---|
| POST `/api/auth/register` | `{username, password, nickname, inviteCode?, email?, emailCode?}` | `{token, user}` (first registrant role=admin). Subject to maintenance mode (503), the registration switch (403), invite code (400) and email verification (400/409/422); if invite-code consumption fails the quota is refunded automatically. When email verification is enabled, `email` + `emailCode` are required; a failed code consumption returns 422 "Verification code is wrong or expired" |
| POST `/api/auth/email-code` | `{email}` | `{ok:true, cooldownSeconds}`; email verification disabled→400, email already bound→409, SMTP unavailable→503; same email has a 60-second cooldown (still 200 during the cooldown, returning the remaining seconds) |
| POST `/api/auth/login` | `{username, password}` | `{token, user}` and sets the `mc_auth` cookie; when the account has 2FA enabled it returns only `{twofa:true, ticket, method}` (`app`/`email`) and the client must call `POST /api/auth/2fa/verify` |
| POST `/api/auth/logout` | — | `{ok:true}`; **no auth required** (available in maintenance mode), only clears the `mc_auth` cookie; does not revoke the JWT, does not kick WS |
| POST `/api/auth/forgot` | `{email}` | `{ok:true}` (unknown emails also return success; dev prints the reset link to the log) |
| POST `/api/auth/reset` | `{token, newPassword}` | `{ok:true}`; `token_version+1` kills all sessions |
| GET `/api/auth/sso/status` | — | `{enabled}`; **no auth**. Whether unified login (aggregated login center) is enabled: true only when `SSO_SITE_URL`/`SSO_HUB_URL`/`SSO_CLIENT_ID`/`SSO_CLIENT_SECRET` are all set; when disabled every sso endpoint below answers 404 |
| GET `/api/auth/sso/start` | `?redirect=` (site-relative path) | 302 → the center's authorize page; the state is HMAC-signed with a one-time nonce (double-bound to a cookie) against login CSRF |
| GET `/api/auth/sso/callback` | center redirect `?code&state` or `?error` | verifies state → exchanges code for token → fetches profile → **binds an existing local account by the center's `sub` first** (`users.sso_sub`; otherwise falls back to username with a matching email / email, and writes the `sub` back on a match) → creates the account when still unmatched → issues a one-time ticket → 302 to `SSO_SITE_URL + SSO_APP_BASE + /sso/callback?ticket&redirect` |
| POST `/api/auth/sso/exchange` | `{ticket}` | `{token, user}`; if 2FA is enabled returns `{twofa:true, ticket, method}` and requires `/api/auth/2fa/verify`; **no auth**, the ticket is single-use and valid for 5 minutes |
| POST `/api/auth/qr/start` | — | `{token, expiresAt, bind}`; **no auth**. Creates a QR session (5 minutes) and renders a QR pointing at `/app/qr/<token>`; also sets the `mc_qr_bind` HttpOnly cookie and returns `bind` for Tauri/native clients to echo in `status` |
| POST `/api/auth/2fa/verify` | `{ticket, code}` | `{token, user}`; **no auth**. Two-factor second step: 6 digits = TOTP / email code (per the enabled method), 8 hex chars = recovery code (single-use); max 5 verification attempts per ticket; success issues the JWT + mc_auth cookie |
| POST `/api/auth/2fa/email-code` | `{ticket}` | `{ok:true, cooldownSeconds}`; **no auth**, emails the second-factor code during login (60s cooldown); validates the ticket without consuming the 5 verification attempts |
| POST `/api/auth/qr/status` | `{token, bind?}` | `{status:"pending"\|"confirmed"\|"expired", token?, user?, twofa?, ticket?, method?}`; **no auth**, polls every 2.5s (dedicated 60/min limit; POST body keeps the ticket out of access logs). Initiator binding: the `mc_qr_bind` cookie or a body `bind` must match the value issued by `start`, otherwise a confirmed ticket is invalidated and returns expired. `confirmed` hands out the desktop JWT once (first poll takes it, retries get expired); with 2FA enabled it returns `{status:"confirmed", twofa:true, ticket, method}` and requires `POST /api/auth/2fa/verify {ticket, code}`; invalidated when the confirmer is banned |
| POST `/api/auth/qr/confirm` | `{token}` | `{ok:true}`; **requires the phone's JWT** (authed group). Authorizes the desktop sign-in; invalid/expired QR→400 |
| GET `/api/me` | — | `User` (with email) |
| PATCH `/api/me` | `{nickname?, email?, avatar?, avatarThumb?, emailCode?}`. **Changing the bound email requires `emailCode`** (sent to the new address; stored and `email_verified=true` only after successful consumption; an empty `email` string means unbind and needs no verification); if the email is unchanged the verification state is untouched; with SMTP unconfigured the change returns 400. avatar/avatarThumb accept `data:image/(png\|jpeg\|webp);base64,…` (frontend compresses to 256×256 / 64×64, server decodes and saves via the current Storage, keeping only URLs in DB) or an on-site upload URL (`Owns` check), empty string clears; legacy data URLs still display | updated `User` |
| POST `/api/me/email-code` | `{email}` (new address) | `{ok:true, cooldownSeconds}`; same as the current email→400, taken by someone else→409, SMTP unavailable→503; 5 times/min per user, 60-second cooldown per email |
| POST `/api/me/logout-others` | — | `{ok:true}`; `token_version+1` invalidates all old JWTs; also actively `KickUser`s all established WS connections of that account (sending `kicked` frames), the current device must log in again too |
| GET `/api/me/sessions` | — | `{sessions: Session[]}`; sign-in sessions of this account (newest first), empty is `[]`. `Session = {id, platform, clientType, appVersion, ip, createdAt, lastSeenAt, current}`; `platform` ∈ `web|desktop|mobile|tablet|other`, `current=true` marks the session making this request; IP is visible only to the owner |
| DELETE `/api/me/sessions/:id` | path param = session ID | `{ok:true}`; revokes the session: the JWT `sid` is invalidated (REST returns 401, WS handshake refused) and its WS connections are kicked; cannot revoke others' sessions (404) |
| GET `/api/client/version` | `?platform=&clientType=&appVersion=` (optional, ≤32 chars) | `{version, minVersion, upgradeRequired, message?}`; **public**. Clients probe compatibility at startup; `minVersion` comes from `MIN_CLIENT_VERSION` (empty = no limit); dotted-numeric comparison, non-numeric segments count as 0 |
| GET `/api/call/config` | — | `{enabled, iceServers:[{urls,username?,credential?}], forceRelay, forceRelayUnavailable, forceRelayReason?, sfuUrl}`; auth required. STUN / TURN (admin settings first, env `STUN_SERVER` / `TURN_*` / `VOICE_GW_*` fallback; voice gateway issues short-lived TURN credentials cached per user until 5 minutes before expiry; static TURN next) and video SFU URL (`site.callSfuUrl` first, `SFU_URL` fallback). `callEnabled=false` → 403. When forced relay has no TURN: `forceRelay=false`, `forceRelayUnavailable=true`, `forceRelayReason` ∈ `turn_not_configured` / `voicegw_config_incomplete` / `voicegw_unreachable` / `voicegw_timeout` / `voicegw_rejected` / `voicegw_server_error` / `voicegw_bad_response` / `voicegw_failed` / `turn_config_incomplete` (raw errors only in server logs) |
| GET `/api/call/quota` | — | `{exempt, limitSeconds, usedSeconds, remainingSeconds, unlimited, voice:{limitMinutes,usedSeconds,remainingSeconds,unlimited}, video:{...}}`; auth required. Current month voice / video quota and usage; admins / owners and `limit_minutes=-1` users are exempt; site value 0 = unlimited (`unlimited=true`, `remainingSeconds=0`) |
| POST `/api/call/usage` | `{seconds>0, mediaType:"audio"\|"video"}` | `{ok:true}`; reports elapsed seconds during a call (max 120 per request, unknown media treated as `audio`), accumulated per media type so sudden disconnects are still settled; hang-up settlement subtracts already-reported seconds |
| GET `/api/me/2fa` | — | `{enabled, method, email}`; the user's own 2FA status |
| POST `/api/me/2fa/totp/setup` | — | `{secret, otpauthUrl}`; generates the TOTP secret (not enabled until enable passes) |
| POST `/api/me/2fa/totp/enable` | `{code}` | `{ok:true, recoveryCodes[]}`; enables the app method + 8 recovery codes (sha256 stored) |
| POST `/api/me/2fa/email/code` | — | `{ok:true, cooldownSeconds}`; purpose=twofa (60s cooldown, SMTP required) |
| POST `/api/me/2fa/email/enable` | `{code}` | `{ok:true, recoveryCodes[]}`; enables the email method |
| POST `/api/me/2fa/disable` | `{password}` | `{ok:true}`; password re-auth disables, clearing the secret and codes |
| GET `/api/users/search` | `?kw=` (≤50) | `User summary[]` (no email, ≤20 rows) |
| GET `/api/friends` | — | `FriendItem[]` (accepted friends; both-direction rows deduped per peer, one row per person) |
| GET `/api/friends/requests` | — | `FriendRequestItem[]` (status=0 pointing at me) |
| POST `/api/friends/apply` | `{toUsername}` | `{ok:true}`; existing 0/1 relation→409 |
| POST `/api/friends/handle` | `{requestId, accept:boolean}` | `{ok:true}`; on accept both sides get status=1 |
| DELETE `/api/friends/:friendId` | path param = **peer user_id** | `{ok:true}`; deletes both status=1 rows, direct conversations kept |
| GET `/api/conversations` | — | `Conversation[]` (with peer assembly, unread) |
| GET `/api/conversations/search` | `?kw=` | `Conversation[]` (type=2 name fuzzy match, ≤20 rows) |
| POST `/api/conversations/single` | `{toUserId}` (must be friends) | `Conversation`; an existing two-person type=1 conversation is reused if found |
| POST `/api/conversations/group` | `{name}` | `Conversation` (creator becomes owner and joins) |
| GET `/api/conversations/:id/messages` | `?beforeId=&afterId=&limit=` (limit default 30, ≤50; with `afterId` it returns an ascending incremental backfill, limit≤200) | `{messages: Message[] (id descending for beforeId / ascending for afterId), hasMore: bool}` |
| DELETE `/api/conversations/:id/messages/:messageId` | — | `{ok:true}`; self-only deletion, writes `message_deletions`, still visible to the peer |
| GET `/api/conversations/:id/members` | — | `ConversationMember[]` (must be a member) |
| POST `/api/conversations/:id/join` | — | `{ok:true}` (type=2; already joined→409) |
| POST `/api/conversations/:id/invite` | `{userIds:number[]}` | `{ok:true, added}`; only your own friends can be invited, at most 50; the whole batch over the cap→422 |
| POST `/api/conversations/:id/invite-link` | `{expiresDays:0-30}` | `{token, path, expiresAt?}`; any member can generate it, 0=permanent |
| GET `/api/invite/:token` | — | `{convId,name,avatar,memberCount}`; **no login required** |
| POST `/api/invite/:token/join` | — | `{ok:true, convId, alreadyMember?}` |
| POST `/api/conversations/:id/leave` | — | `{ok:true}` (owner can't leave→422) |
| DELETE `/api/conversations/:id` | — | `{ok:true}`; deletes only your own inbox row, does not leave the group, does not delete messages |
| POST `/api/conversations/:id/clear` | `{upToId?}` | `{ok:true, clearedBeforeId}`; clears my history (message bodies are kept) |
| POST `/api/conversations/:id/read` | `{upToId}` | `{ok:true}`; clears unread and `mention_unread`, writes last_read_message_id, pushes `read` frames to online members |
| GET `/api/conversations/:id/read-cursors` | — | `{cursors: {"<userId>": <lastReadMessageId>}}`; current read cursor of every member (offline backfill for read/sent state, reads `user_conversations.last_read_message_id`); must be a member, non-members get 403 |
| PATCH `/api/conversations/:id/prefs` | `{pinned?:bool, muted?:bool, archived?:bool}` (at least one) | `{ok:true, pinned, muted, archived}`; **personal preferences**, affecting only the caller's own inbox row; omitted fields stay unchanged |
| PUT `/api/conversations/:id/announcement` | `{content}` (≤500 chars, empty string=revoke) | `{ok:true}`; group owner only, `type=2` only; pushes `conv_change` to all members after the change |
| GET `/api/conversations/:id/files` | — | `ConversationFile[]` (`{id,conversationId,uploaderId,uploaderName,name,url,size,createdAt}`, newest→oldest, ≤100, `[]` when empty) |
| POST `/api/conversations/:id/files` | `{name(1-120), url, size}` | `ConversationFile`; `url` must belong to this site's storage |
| DELETE `/api/files/:id` | — | `{ok:true}`; uploader or group owner |
| GET `/api/stickers` | — | `Sticker[]` (`{id,url,createdAt}`, `[]` when empty) |
| POST `/api/stickers` | `{url}` | `Sticker`; idempotent per URL; cap 200; URL must belong to this site's storage |
| DELETE `/api/stickers/:id` | — | `{ok:true}`; only your own |
| PATCH `/api/conversations/:id` | `{name}` | `{ok:true}` (owner only) |
| PUT `/api/conversations/:id/avatar` | `{avatar}` (empty string=restore default) | `{ok:true}`; group owner / admin; URL must belong to this site's storage |
| POST `/api/conversations/:id/kick` | `{userId}` | `{ok:true}` (group owner / admin; can't kick self / the owner / another admin→403/422) |
| POST `/api/conversations/:id/admin` | `{userId, admin:boolean}` | `{ok:true}`; group owner only, the owner's role can't be changed |
| POST `/api/conversations/:id/mute` | `{userId, minutes:0-43200}` | `{ok:true, mutedUntil?}`; group owner / admin; 0=unmute; can't mute the owner / another admin |
| POST `/api/conversations/:id/mute-all` | `{muted:boolean}` | `{ok:true}`; group owner / admin; after mute-all the owner and admins can still speak |
| POST `/api/conversations/:id/transfer` | `{userId}` (must be a member) | `{ok:true}`; roles swapped |
| POST `/api/upload?kind=image\|audio\|sticker\|file\|video` | multipart `file` (image ≤8 MB / audio ≤5 MB / sticker ≤2 MB / group file ≤20 MB / **video ≤30 MB, all configurable in the admin console**) | `{kind, size, url}`; **the real type is determined from the file header** (spoofed extensions → 400); **streamed processing** (multipart segments go straight to the storage layer, the file never lands in memory whole); 10 times/min rate limit per user. **Images are converted to WebP server-side**: static JPEG/PNG under `kind=image\|sticker` is converted before writing/uploading (max edge 1600, quality 82, alpha preserved); GIF animations, pixel-bomb sources, conversion failures or larger outputs keep the original — upload never fails because of conversion. Covers non-browser clients too. **One file per image**: no thumbnail is generated, so bubbles and the lightbox share the same file |
| GET `/uploads/<year>/<month>/<file>` | — | Static file (always mounted, compatible with legacy URLs). **Login required**: `Authorization: Bearer` or same-origin `mc_auth` cookie (`UploadAuth`); not logged in 401, banned 403; directory listing 404; `Cache-Control: private, max-age=31536000, immutable` (random immutable filenames, browser-private cache only — never shared proxies), `ETag` (mtime+size, conditional 304), `X-Content-Type-Options: nosniff`. Stdlib `FileServer` provides Range/206 and `If-Modified-Since` for video seeking and streaming; gzip excludes this path. In maintenance mode non-admins can't access it. In S3 mode new files are served by the bucket/CDN and do not go through this auth |
| GET `/api/favorites` | `?limit=1..200` (default 100) | `FavoriteItem[]` (by favorite time descending); **returns `[]` rather than `null` when empty** |
| POST `/api/messages/:messageId/favorite` | — | `{ok:true}`; must be a member of the conversation the message belongs to; idempotent |
| DELETE `/api/messages/:messageId/favorite` | — | `{ok:true}` |
| GET `/api/search/messages` | `?kw=(1–50 chars)&convId=&limit=(1–100, default 30)` | `SearchHit[]` (`[]` when empty). With `convId` it is an in-conversation search (must be a member), without it a global search (only conversations I have joined); **keywords of ≥2 characters use FULLTEXT ngram phrase matching** (migration `0022`, index created idempotently at startup), single characters and index failures fall back to LIKE; recalled, admin-deleted and self-deleted messages are excluded, ordered by id descending; for direct chats `convName` is filled with the peer's nickname |
| GET `/api/users/:id/block` | — | `{blocked:boolean}`; whether I have blocked that user |
| POST `/api/users/:id/block` | — | `{ok:true}`; idempotent; can't block yourself |
| DELETE `/api/users/:id/block` | — | `{ok:true}` |
| POST `/api/messages/:messageId/report` | `{reason:1-200 chars}` | `{ok:true, duplicate?:boolean}`; must be a conversation member; recalled→422 |
| POST `/api/messages/:messageId/admin-delete` | — | `{ok:true, duplicate?:boolean}`; site admin or the group owner / admin of that group; broadcasts `message_admin_deleted` |
| GET `/api/push/key` | — | `{enabled:boolean, key:string}`; `enabled=false` when VAPID is unconfigured |
| POST `/api/push/subscribe` | `{endpoint,p256dh,auth}` | `{ok:true}` |
| DELETE `/api/push/subscribe` | `?endpoint=` | `{ok:true}` |
| GET `/api/plugins` | — | `Plugin[]` (installedBy=me, createdAt desc) |
| GET `/api/plugins/active` | — | `Plugin[]` (enabled=1 and global_disabled=0) |
| GET `/api/plugins/:id/code` | — | `text/javascript` source (must be own install; global_disabled→403) |
| POST `/api/plugins/upload` | body = plugin file bytes (`Content-Type: application/octet-stream`, ≤1MB); `?lang=ts\|js` selects the language, omitted means inferred from source features | `Plugin` (default enabled=false); hitting "own + same name" upgrades in place, response header `X-Plugin-Updated: true`; when the upgraded `permissions` / `allowedHosts` set differs, the response also carries `X-Plugin-Perms-Changed: true` (the frontend must re-confirm); installs and upgrades are written to the audit table (`plugin_install` / `plugin_update`) |
| POST `/api/plugins/from-url` | `{url}` | `Plugin`; §6 SSRF checks run before fetching; same-name upgrade semantics as above (incl. `X-Plugin-Perms-Changed` and auditing) |
| PATCH `/api/plugins/:id` | `{enabled:boolean}` | updated `Plugin` |
| DELETE `/api/plugins/:id` | — | `{ok:true}` |
| GET `/api/admin/stats` | — | `{users:{total,today,banned,admins}, conversations:{single,group}, messages:{total,today}, plugins:{installed,enabled,disabled}, online, uptimeSeconds, goVersion}` |
| GET `/api/admin/users` | `?page=&pageSize=&kw=&role=&status=` (`kw` matches username/nickname, `role`=user\|admin, `status`=active\|banned) | `{users: AdminUserRow[], total, page, pageSize}`; AdminUserRow = User + `createdAt` |
| GET `/api/admin/users/:id` | — | `{user: AdminUserRow, stats:{conversations,messages,plugins}, online}` |
| PUT `/api/admin/users/:id` | `{nickname?, email?}`; nickname 1-20 chars, email may be blank to unbind | `{user: AdminUserRow}`; admins may edit ordinary users, non-owner cannot edit admin/owner; changing email clears the verified flag |
| POST `/api/admin/users/:id/kick` | — | `{ok:true, wasOnline}`; disconnects only, no ban (the user can log in again immediately) |
| POST `/api/admin/users/:id/ban` | `{days:0-3650, reason?}` (0=permanent) | `{ok:true}`; tv+1 and pushes `kicked` to all their connections |
| POST `/api/admin/users/:id/unban` | — | `{ok:true}` |
| POST `/api/admin/users/:id/reset-password` | — | `{newPassword}` (random 12 chars; tv+1 force logout) |
| GET `/api/admin/users/:id/call-quota` | — | `{quota}`; user's monthly voice / video call quota and remaining time (`voice` / `video` / `remainingTotalSeconds` / `totalUnlimited`) |
| PUT `/api/admin/users/:id/call-quota` | `{limitMinutes?: >=-1, reset?:bool}` | `{quota}`; `0` = site default, `-1` = unlimited, positive = monthly voice cap (voice dimension only); `reset=true` clears this month's usage keeping the limit; audit `set_call_quota` |
| GET `/api/admin/call/stats` | — | `{voice, video}`; users currently in voice / video calls |
| GET `/api/admin/call/connections` | — | `{connections: CallConnectionView[]}` (callId/mediaType/group/convId/userId/userName/peerId/peerName/fromUser*/toUser*/protocol/port/candidateType/relayKind/connectedAt) |
| POST `/api/admin/call/drop` | `{scope:"all"\|"audio"\|"video", message?}` | `{ok:true, voice, video, operator}`; batch drop; affected users receive `call.ended{reason:"admin"}` plus a `notice` with the admin message; audit `drop_calls` |
| POST `/api/admin/call/drop-conn` | `{callId, userId, message?}` | `{ok:true, operator}`; drop one connection (direct call ends, group call removes the member); 404 when absent; audit `drop_call_conn` |
| POST `/api/admin/disconnect-all` | `{message?}` | `{ok:true, conns}`; disconnects every connection (WS + voice + video); clients receive `disconnected` and auto-reconnect; audit `disconnect_all` |
| GET `/api/admin/plugins` | `?page=&pageSize=` | `{plugins: AdminPluginRow[], total, page, pageSize}`; **aggregated by name**: `{name, version, installCount, enabledCount, globalDisabled, createdAt}` |
| POST `/api/admin/plugins/global-disable` | `{name, disabled:boolean}` | `{ok:true, affected}`; updates all installs of that name, effective for all users immediately |
| POST `/api/admin/plugins/purge` | `{name, userId?:0}` | `{ok:true, affected}`; **physically deletes** the install records of that name (`userId=0` means all users); 404 when there are no records |
| POST `/api/admin/users/:id/role` | `{role:"user"\|"admin"}` | `{ok:true, changed}`; **owner only**; demoting the last admin returns 403; role changes take effect immediately (the auth middleware queries the DB every time) |
| POST `/api/admin/announce` | `{content}` (1-1000 chars) | `{ok:true, convId, messageId, recipients}`; writes into the system conversation (`conversations.type=3`) and pushes to all users via WS |
| GET `/api/admin/audits` | `?page=&pageSize=` | `{audits: AdminAudit[], total, page, pageSize}`; `AdminAudit = {id, adminId, action, targetType, targetId, targetName, detail, ip, createdAt}`, descending |
| GET `/api/site` | **no login required** | `{name, allowRegister, maintenanceMode, maintenanceMessage, requireInviteCode, requireEmail, requireEmailVerify, maxMessageLength, recallMinutes, maxGroupMembers, maxImageMB, maxAudioMB, maxFileMB, maxVideoMB, uploadRelayFallback, call:{enabled,configured}, e2eeEnabled, mediaDomains}`; `call.enabled` is the admin call switch (default on), `call.configured` tells whether any call server (STUN / TURN / voice gateway) is configured (the frontend only shows call entries when `enabled && configured`); `mediaDomains` is the external media domain allowlist (empty = trust none). Public fields only (TURN credentials and SFU URL never appear here), still available in maintenance mode. `requireEmail` = whether email is required at registration (true whenever the switch is on, including the first account); `requireEmailVerify` = whether a code is also needed (switch && SMTP available && accounts already exist; the first account is exempt). Both are the **effective values**. The response carries a strong `ETag`; a matching `If-None-Match` returns `304` with no body. The serialized payload uses a 2-second upper-bound cache invalidated immediately when the config revision changes; failures return `500 {"error":...}` |
| GET `/api/admin/settings` | — | `{smtp:{...}, redis, storage, site:{name,allowRegister,maintenanceMode,maintenanceMessage,requireInviteCode,requireEmailVerify,callEnabled,callForceRelay,callStunServers,callQuotaMinutes,callVideoQuotaMinutes,callVoiceGwUrl,hasCallVoiceGwSecret,callTurnUrl,callTurnUser,hasCallTurnPass,callSfuUrl,e2eeEnabled,mediaDomains}, chat:{...}, upload:{...,uploadRelayFallback}, security:{...}, smtpEnabled, redisEnabled, storageApplied, redisNeedsRestart}`; **secrets are only exposed as hasXxx, never echoed back** (`sesSecretId` / `callVoiceGwUrl` / `callTurnUrl` / `callTurnUser` are public identifiers); site / chat / upload / security show the **currently effective values**; `callStunServers` is comma-separated and `mediaDomains` is newline-separated |
| PUT `/api/admin/settings` | `{smtp?, redis?, storage?, site?, chat?, upload?, security?, uploadRelayFallback?}`; `site.call*` / `e2eeEnabled` / `mediaDomains` omitted keep their stored value | `{ok:true, redisNeedsRestart, storageApplied}`; **presence aware**: sections absent from the request are not written; `smtp` and `storage` are additionally checked per field; an explicitly submitted empty string is still written; empty secret fields = unchanged; mail transports take effect immediately, Redis needs a restart; site / chat / upload / security **take effect immediately**; out-of-range values return 400; `callSfuUrl` must be an absolute `ws://` / `wss://` URL; writes audit `save_settings` |
| GET `/api/admin/invites` | — | `InviteCode[]` (`{id,code,createdBy,creator,maxUses,uses,expiresAt,disabled,createdAt}`, newest→oldest) |
| POST `/api/admin/invites` | `{maxUses:1-1000, expiresDays:0-365, count:1-20}` | `InviteCode[]`; the code is a crypto/rand 12-byte hex string (24 chars) |
| POST `/api/admin/invites/:id/disable` | `{disabled}` | `{ok:true}`; disable / re-enable, never delete (keeps the audit trail) |
| POST `/api/admin/settings/smtp/test` | `{to}` | `{ok:true}`; sends a test mail over the current transport (SMTP / API / SES); failure returns 400 "发送失败，请检查邮件服务器配置" with details only in the server log (no credential leakage); writes the audit `test_smtp` |
| GET `/api/admin/storage/stats` | — | `{files,bytes,referenced,orphans,orphanBytes}`; local storage only |
| POST `/api/admin/storage/gc` | `{dryRun?:boolean}` | `{ok:true,dryRun,deleted,freedBytes}`; deletes files not referenced by messages / stickers / group files / avatars |
| GET `/api/admin/backups` | — | `{backups: BackupFile[], dir}`; `BackupFile = {name,size,createdAt}` |
| POST `/api/admin/backups` | — | `{ok:true,file}`; requires `mysqldump` (`MYSQLDUMP_PATH`) |
| GET `/api/admin/update/status` | — | `{available,busy,phase,log,error?,version,commit,channel,repo?,progress,auto,deploy,settings,github,boot}`; `channel` = update channel `stable` / `beta` (prerelease); `repo` = repo hosting the releases; `auto` = automatic-update runtime state (see entity shapes below); `log` = current job log window `{start,end,total,more,lines}` |
| GET `/api/admin/update/check?channel=stable\|beta` | — | `{upToDate,local,remote,remoteTag,remoteMsg,remoteNotes?,channel,prerelease?,assets?}`; `channel` omitted or invalid falls back to the owner-persisted update channel (`DATA_DIR/logs/update-channel`); Stable queries GitHub `/releases/latest`; Beta takes the highest version from the Release list (prerelease newer than same-base formal release); `remoteNotes` = plain-text release notes (truncated to 8 KB server-side); `assets` = `[{name,size,url,sha256?}]` |
| POST `/api/admin/update/start` | — | `{started:true}`; systemd deployments only; unavailable when `WEB_UPDATE=false`; writes the audit `web_update` |
| GET `/api/admin/update/log?before=&limit=` | — | current job log window `{start,end,total,more,lines}`; last 30 lines by default, `before` cursor pages back, `limit` defaults to 30, max 100 |
| GET `/api/admin/update/jobs?limit=20` | — | `{jobs:[{id,trigger,mode,startedAt,endedAt?,result,fromSha?,toSha?,linesTotal,logFile}]}`; recent jobs, newest first; `limit` defaults to 20, max 50; `mode` records the update channel used (`stable` / `beta`); on startup a job left in `restarting` is settled to `success` |
| GET `/api/admin/update/jobs/:id/log?before=&limit=` | — | historical job log window `{start,end,total,more,lines}`; 404 when the job does not exist |
| PUT `/api/admin/update/channel` | `{"channel":"stable"\|"beta"}` | `{channel}`; site owner only; persists the preferred update channel to `DATA_DIR/logs/update-channel` and re-applies the auto-update schedule; writes the audit `web_update_channel` |
| POST `/api/admin/update/mode` | `{"channel":"stable"\|"beta"}` (legacy `{"mode":"release"}` → `stable`) | `{channel}`; compatibility alias for the update channel preference (deprecated) |
| POST `/api/admin/update/auto/enable` | `{"password"}` | `{enabled:true}`; site owner only and requires the current admin login password (403 when it does not match); `WEB_UPDATE=false` returns 400; auto-update follows the current update channel; a rejected switch returns 400 with the reason; writes the audit `web_update_auto` |
| POST `/api/admin/update/auto/disable` | — | `{enabled:false}`; site owner only, no password needed (lowering a privilege is not gated); writes the audit `web_update_auto` |
| GET `/api/admin/outbox/failed?limit=20` | admin / owner | `MessageOutbox[]`: dead-letter events that exceeded the 10-attempt retry limit, newest first, `limit` defaults to 20 (max 200). Fields `{id,messageId,conversationId,clientMsgId,status,attempts,lastError,createdAt,updatedAt}`; excludes `recipients_json` / `plugin_payload` to avoid leaking member snapshots and plugin data |
| POST `/api/admin/outbox/:id/replay` | admin / owner | `{ok:true,replayed:true}`; only `failed` rows can be replayed: zeroes attempts, clears last_error, sets `next_attempt_at=now` back to `pending` for the next worker pass (at-least-once; frontends dedupe by message id / clientMsgId). Non-failed or missing rows return `{ok:false,replayed:false}`; writes audit `outbox_replay` |
| GET `/api/health` | no auth | `{"status":"ok"}` (Nginx/container probes; equivalent to `livez`, kept for compatibility) |
| GET `/api/livez` | no auth | `{"status":"ok"}`; **liveness probe**, touches no external dependency. A database hiccup should shed traffic, not restart the process |
| GET `/api/readyz` | no auth | Readiness probe. `200 {"status":"ok","checks":{...}}`; `503 {"status":"unavailable","checks":{...},"error":"服务未就绪"}` when the database ping fails, the oldest outbox backlog exceeds 5 minutes, or the backlog query fails. `checks.database` is `ok` / `unreachable` / `unconfigured`; `checks.outbox` is `{state,pending,oldestSeconds}` with `state` in `ok` / `lagging` / `unreadable`, and the whole check is omitted where outbox is disabled (synchronous dispatch); `pending` counts pending + processing, and processing rows count as overdue from lease expiry (`claimed_at` + 2 minutes). Maintenance mode does not affect this endpoint |
| GET `/api/version` | no auth | `{version, commit, buildTime}` (injected at build via ldflags; `go run` yields `dev/unknown`) |
| GET `/api/metrics` | `Authorization: Bearer` required when `METRICS_TOKEN` is non-empty | Prometheus text format |

#### 3.2.1 End-to-end encryption (enabled by default + server-escrowed conversation keys)
E2EE is enabled for all conversations by default (migration `0047_e2ee_escrow` backfills existing conversations and new conversations default to `e2ee_enabled=1`; the admin global switch `e2ee.enabled` defaults to on and, when explicitly `false`, makes all conversations plaintext). Ciphertext is self-described by the `enc1.`/`enc2.` content prefix, so **message field names are unchanged**; toggles broadcast a downstream `e2ee_state` frame, synced to golden contracts and client copies.

The server uses **plan A escrowed conversation keys**: a verified conversation member calls `GET /api/e2ee/conversations/:id/key` and receives the plaintext key directly (base64url 32 bytes), so new devices, re-logins and membership changes need neither a passphrase identity nor per-member wrapping. The trade-off is that the server (admin) can decrypt with the escrowed key. The legacy X25519 identity / per-member wrapped-key endpoints (`/e2ee/identity*`, `/e2ee/conversations/:id/keys`) are deprecated: they remain only for old-data compatibility and history decryption; new clients only need `GET /api/e2ee/conversations/:id/key`.

| Endpoint | Auth | Notes |
|---|---|---|
| PUT `/api/e2ee/identity` | login | `{publicKey, backup}`: base64url X25519 key (32 bytes decoded), backup ≤8KB |
| GET `/api/e2ee/identity` | login | `{backup, publicKey, registered}`: own backup plus registered public key so restore can verify the decrypted identity |
| GET `/api/e2ee/identities?userIds=1,2` | login | `{identities:{userId:publicKey}}` (≤500); unregistered users omitted |
| GET `/api/e2ee/conversations/:id/key` | member | `{enabled, key?, keyId?, keys?:[{keyId,key}], found, fromPublicKey?, wrappedKey?}`: when enabled returns the current escrowed key `key` and version `keyId` (generated/sealed if missing, initial keyId=1); `keys` lists current + historical versions for decrypting old `enc1./enc2.` ciphertext; after disabling it still returns existing keys read-only; legacy fields remain |
| POST `/api/e2ee/conversations/:id/rotate` | group: owner/admin; single: member | `{ok:true, keyId}`: rotates current CK (old key archived in `e2ee_conv_secret_versions`, new keyId = max(current, historical keyId) + 1, new messages use `enc2.`), broadcasts `e2ee_state` so clients refetch key list, writes audit `e2ee_rotate` |
| PUT `/api/e2ee/conversations/:id/keys` | member | `{fromPublicKey, keys:[{toUserId,wrappedKey}]}`; `fromPublicKey` must equal the caller's registered key; each target must be a member (≤500) |
| PUT `/api/e2ee/conversations/:id` | enable: member; disable: member for direct chats / owner or admin for group chats | `{enabled}`; disabling keeps keys so old ciphertext stays readable; re-enabling a conversation with no encrypted history clears current and historical versions in one transaction (keyId restarts at 1); toggles are audited and broadcast as `e2ee_state` |
| PUT `/api/e2ee/conversations/:id/protected-urls` | member | `{urls:[]}` of normalized `/uploads/` paths (≤100, deduplicated, no `..`/`//`/external URLs) added to the orphan-GC protection set; GC prunes entries whose files no longer exist |

- **Downgrade**: when `content` starts with `enc1.` or `enc2.` the server skips profanity / chatcard deep checks / media URL ownership; `mentions` is cleared; length is checked on ciphertext bytes (≤48KB under the 64KB frame cap); conversation lists return `lastMessageType:"encrypted"` with an empty preview for encrypted last messages (clients show `[Encrypted message]`); search excludes `enc1.%`/`enc2.%`; orphan GC skips reported protected URLs.
- **Key hierarchy**: 32-byte conversation key. Plan A escrow: sealed in `e2ee_conv_secrets` as `v2:base64url(nonce12 || AES-256-GCM(KEK, ck))` where `KEK = HKDF-SHA256(master key, salt=convId 4 bytes big-endian, info="mc-escrow-ck-v2")` and AAD is `mc-escrow-ck-v2|<convId>`; prefixless legacy values are still opened with `AES-256-GCM(master key, nonce12, aad="mc-escrow-ck|<convId>")` and lazily re-sealed as v2 on read. The master key comes from `E2EE_MASTER_KEY` (falls back to a `JWT_SECRET` derivation); old master keys can be listed in `E2EE_MASTER_KEY_PREVIOUS` (comma/semicolon/whitespace separated) for rotation. Legacy: X25519 identity key + passphrase `PBKDF2-SHA256(salt16,310000) → AES-256-GCM` backup and per-member `ECDH→HKDF-SHA256(salt=convId,info=mc-e2ee-ck-wrap)→AES-GCM` wrapping. Messages use `AES-256-GCM(CK,nonce12,aad="mc-e2ee|<convId>|<purpose>")` with purpose `msg`/`edit`; envelopes `enc1.` + base64url(`[ver=1][nonce12][ciphertext+tag]`) and `enc2.` + base64url(`[ver=2][keyId4][nonce12][ciphertext+tag]`); key rotation archives old keys in `e2ee_conv_secret_versions`. See design doc §13.28.
- **Client integration**: check the toggle and fetch `key`; encrypt before sending only for text-like content (text, edit, chatcard) and never fall back to plaintext if encryption fails; media/file messages carry plaintext URLs and are not encrypted; decrypt incoming `enc1.`/`enc2.` content (by keyId) before rendering by `msgType` and show a placeholder when decryption fails; report `/uploads/` URLs embedded in encrypted content (e.g. merged-forward cards) via `protected-urls`; update the toggle on `e2ee_state` and clear cached conversation keys when disabled.
- **On-device Agent (P4)**: E2EE conversations reject the server-side Agent; the client decrypts/generates locally and encrypts a `{v:1,kind:"agent",agent,text}` envelope with the same `enc1.` format, sending it as a normal `chat` message. The server sees zero plaintext bytes and WS/REST fields are unchanged; the trade-off is no server-side audit/approval for on-device Agents, and older clients see the JSON.
- **Limits**: no forward secrecy; in escrow mode the server/admin can decrypt (intended for admin review); metadata (peers, time, `msgType`, ciphertext length) is visible.

#### 3.2.2 Agent conversation runtime (P0)

| Endpoint | Auth | Notes |
|---|---|---|
| GET `/api/agents` | login | `Agent[]`: Agents I created (including prompt and quotas); `[]` when empty |
| POST `/api/agents` | login | `{name, model?, systemPrompt?, avatarColor?, ratePerMin?, dailyLimit?, maxTokens?}` → `Agent`; name 1–30 and unique per owner; defaults ratePerMin=6, dailyLimit=200, maxTokens=2048 |
| GET `/api/agents/:id` | owner | `Agent`; non-owner → 404 |
| PATCH `/api/agents/:id` | owner | Same optional fields + `enabled?` → `Agent`; quota changes apply immediately |
| DELETE `/api/agents/:id` | owner | `{ok:true}`; soft delete (enabled=0, unbound from all conversations); history keeps sender snapshots |
| GET `/api/conversations/:id/agents` | conversation member | `AgentBrief[]`: bound Agents with enabled=1 |
| POST `/api/conversations/:id/agents` | conversation member | `{agentId}` → `{ok:true}`; only Agents you created; repeated binding is idempotent; broadcasts `conv_change{meta:true}` |
| DELETE `/api/conversations/:id/agents/:agentId` | Agent owner / group owner or admin | `{ok:true}`; the Agent can no longer be invoked; history is kept |
| GET `/api/conversations/:id/agent-runs` | conversation member | `?limit=1..50` (default 20) → `AgentRun[]` newest first; use it to find a running run after reconnect |
| GET `/api/conversations/:id/agent-runs/:runId` | conversation member | `?afterSeq=0` → `{run: AgentRun, events: AgentRunEvent[]}`; events ascending, only seq>afterSeq |
| GET `/api/agents/:id/audits` | owner | `?limit=1..200` (default 50) → `{audits: AgentAudit[]}`; hashes only, no prompt/reply text |
| GET `/api/agent-workflows` | login | `?convId=` (optional) → `AgentWorkflow[]` created by the caller, newest first |
| POST `/api/agent-workflows` | login | `{name,agentId,convId,prompt,intervalMinutes,enabled?}` → `AgentWorkflow`; name 1-30 unique per owner; interval 5-10080; caller must be a member, own the Agent and it must be bound; duplicate name → 409 |
| PATCH `/api/agent-workflows/:id` | owner | `{name?,prompt?,intervalMinutes?,enabled?}` → `AgentWorkflow`; changing interval/re-enabling pushes nextRunAt to now+interval |
| DELETE `/api/agent-workflows/:id` | owner | `{ok:true}`; already-sent messages are kept |
| GET `/api/agents/:id/audits/verify` | owner | Verifies the append-only hash chain → `{ok, count, brokenAt?}`; `count` is the number of hashed rows verified, `brokenAt` the audit id where the chain breaks (or `last_id` for a head mismatch) |

- **Invocation goes through WS `agent.invoke` only**; REST handles management, binding and replay.
- **E2EE conversations** reject server-side Agents (`加密会话暂不支持服务端 Agent`) before creating a prompt or calling upstream; the on-device Agent is P4.
- **Quotas**: each invoke is limited by the message limiter (20/min), `ratePerMin` (per invoker) and `dailyLimit` (runs per invoker per day); over-limit returns `agent_error` without creating a prompt.
- **Audit**: run start/end/failure/cancel each write one `agent_audits` row. From P1 every row carries `prevHash/hash`; `agent_audit_heads` keeps the per-Agent head and appends are serialized with a row lock in the same transaction. P0 rows with an empty hash are pre-chain history and skipped; field edits, middle-row deletions and tail deletions are located via `brokenAt`.

### 3.3 WebSocket (`/ws`)

- Connection: `GET /ws?token=<JWT>`; the handshake validates signature, tv, session `sid` revocation and ban; failures close directly (401/403 responses)
- Client identity: the handshake may include `?platform=desktop&clientType=tauri&appVersion=0.1.0` (all optional); the server records them on that `sid` for `/api/me/sessions`. Browser origins are still subject to the `FRONTEND_URL` whitelist; native/Tauri clients without `Origin` pass (still token-protected)
- Heartbeat: client sends `{"type":"ping"}` every 25s, server replies `{"type":"pong"}` immediately; server read timeout 60s disconnects
- Uplink & downlink frames **match `web/src/types/proto.ts` field for field** (the `chat` frame's `msgType` is a string; plugin custom types pass through and are stored)
- Every uplink frame first checks "is the sender a member of `convId`", otherwise replies `{"type":"error","reason":"..."}`
- Send pipeline (design doc §9.1): member/ban/rate checks → `client_msg_id` unique-index idempotency (duplicates **replay the original message frame**) → write messages → batch upsert user_conversations (unread+1 for non-senders) → fan-out `message` to online members → push `conv_change` to receivers with unread
- Recall: only by the sender, within `chat.recallMinutes` minutes (configurable in the admin console, **0 = recall disabled**, returning "Recall is disabled on this site"); if a receiver's `last_read_message_id < recalled id`, unread-1; persisted together with `recalled_at`, and the broadcast frame `{"type":"recall","messageId","convId","recalledAt"}` carries the server time (the client uses it to keep the notice visible for 3 minutes, consistent across devices)
- Edit: uplink `{"type":"edit","messageId":<id>,"content":"<new body>"}`; **only the sender, within 5 minutes of creation, on a non-recalled `text` message**; content length and sensitive-word validation are the same as sending; on success `edited_at` is written and `{"type":"message_update","id":<id>,"convId":<id>,"content":"<new body>","editedAt":"<RFC3339>"}` is broadcast to all members of the conversation
- Delivered: after a direct-chat receiver gets a message it uplinks `{"type":"delivered","messageId":<id>}`, the server forwards it only to the sender as `{"type":"message_delivered","messageId","convId","userId"}`
- Emoji reactions: uplink `{"type":"reaction","messageId","emoji","action":"set"|"remove"}`; at most one emoji per person per message, broadcasting the delta `{"type":"reaction","messageId","convId","emoji","before?","userId","action"}`
- Admin delete: after REST `POST /api/messages/:id/admin-delete` succeeds, `{"type":"message_admin_deleted","messageId","convId"}` is broadcast and each client removes it from the chat history
- Image/audio/sticker/video: the `chat` frame's `content` must be a URL uploaded to this site, otherwise an `error` frame is returned and the message dropped (no external links)
- Length: `content` is capped at `chat.maxMessageLength` (configurable 100–5000 in the admin console); over the limit returns an `error` frame "Message must be 1-N characters"; **uplink frame byte cap 64 KB** (`ws/serve.go` `maxMsgSize`, must cover 5000 UTF-8 chars + JSON overhead)
- Sensitive words: a text message matching `chat.blockedWords` is rejected (degenerating to an `error` frame); edits are validated the same way
- Maintenance mode: non-admin handshakes get 503 `{"error":"站点维护中","maintenance":true}` — REST is blocked but existing connections could still send/receive, which would mean no blocking at all, so the handshake must block too
- Replies & @: the `chat` frame may carry `replyToId` (must be in the same conversation) and `mentions` (an array of group member ids); the downlink `message` frame carries back the `replyTo` summary and `mentions` so receivers can render the quote block and highlights without extra lookups
- Forced logout: tv change / ban / admin reset → push `{"type":"kicked","reason":"..."}` to all the user's connections, then close
- Profile changes: after `PATCH /api/me` changes nickname or avatar, push `{"type":"user_change","userId","nickname","avatar","avatarColor"}` to friends, co-members and the user's other connections; the frontend updates conversation list, friend/request lists and group member avatars in place, no refresh
- E2EE state: after `PUT /api/e2ee/conversations/:id`, push `{"type":"e2ee_state","convId","enabled","byUserId"}` to all conversation members. Disabling is owner/admin-only; peers switch state in place so nobody keeps sending under the old encryption mode. The toggle is also written to `admin_audits` (`action=e2ee_toggle`)

#### 3.3.1 Voice / video call signaling (one-to-one + group voice)

- **The server only relays signaling, issues config and settles quota — never touches media**: media travels via browser `RTCPeerConnection` (direct / P2P / TURN / SFU). It does not decode or record calls; the only persisted data are the monthly quota rows in `call_quota` and the call-record message written after a call (`msg_type='call'`, `content` snapshot `{peerId, mediaType:"audio"|"video", seconds, callerName}` — written when answered and lasting ≥1s, sender is the caller, visible to both sides and clickable to call again; `callerName` is the caller's nickname falling back to username).
- **Admin switch**: `site.callEnabled` defaults on; off hides entries, makes `GET /api/call/config` return 403 and rejects all `call.*` WS signaling with an `error` frame. `/api/site` only exposes `call:{enabled, configured}`; TURN credentials and the SFU URL never appear there.
- **Call config** (`GET /api/call/config`): `iceServers` assembled from voice-gateway short-lived TURN (cached per user until 5 min before expiry) → static TURN → env `TURN_*`; multi-STUN from `callStunServers` or `STUN_SERVER`. `forceRelay` is only true when TURN was actually issued; otherwise `forceRelayUnavailable=true` + reason code, and the frontend silently retries; if still unavailable and `sfuUrl` is configured it falls back to SFU (voice included), otherwise it shows the reason and ends the call (never falls back to direct/P2P).
- **Quota**: voice default 300 min/month, video default 60 min/month (0 = unlimited); per-user `call_quota.limit_minutes` (0 = site default, -1 = unlimited, positive minutes, voice only); admins / site owners exempt. Invite / accept / group join / media switch all check the target media quota; when exhausted the server replies with an `error` frame (`本月通话时长已用尽！`, or `对方本月通话时长已用尽！` for switches). On hang-up / leave / disconnect, elapsed time is charged to the current month and already-reported seconds (`call.usage` frame / `POST /api/call/usage`) are subtracted.
- **One-to-one uplink** (all carry a 128-bit random `callId`; SDP/ICE still capped at 64KB):
  - `call.invite {callId, toUserId, mediaType:"audio"|"video", convId?}` — target must be online and friends or co-members; rings **all** target connections; busy or duplicate id → `call.busy`.
  - `call.accept / call.reject {callId}` — only the first accept wins; 60s no-answer auto-rejects; other devices of the callee get `call.ended{reason:"accepted-elsewhere"}`.
  - `call.offer / call.answer {callId, sdp}` and `call.ice {callId, candidate}` — **no `toSid`**; target device derived from `callId` + sender identity.
  - `call.hangup {callId}` — broadcasts `call.ended` to both sides.
  - `call.usage {callId, seconds}` — reported every 15s, de-duplicated at settlement.
  - `call.switch {callId, mediaType:"audio"|"video"}` — either side switches voice ↔ video; both sides' target quota is checked, elapsed time is settled under the old media type, SFU token is reissued for video and TURN re-prepared for voice.
  - `call.video-state {callId, video}` — camera / screen-share state; peer receives `call.peer-state` (both off >60s auto-switch to voice; either on auto-switch to video).
  - `call.transport {callId, protocol:"udp"|"tcp"|"", port, candidateType, relayKind:"turn"|"sfu"|"none"|""}` — reported every 3s for the admin connection list (SFU reports tcp/443).
  - `call.diag {callId, phase:"retry"|"final", attempt, reason, hasRelay?, relayMs?, score?}` — SFU retry progress / final diagnosis, forwarded to the peer only, never stored.
- **One-to-one downlink**: `call.incoming {callId, fromUserId, fromSid, nickname?, avatar?, mediaType}`, `call.accepted`, `call.rejected / call.busy`, `call.offer/answer`, `call.ice`, `call.sfu {callId, token}` (short-lived SFU room token signed with `JWT_SECRET`), `call.switched {callId, mediaType, by}`, `call.peer-state`, `call.diag {callId, fromUserId, ...}`, `call.ended {callId, reason?}` (`hangup` / `timeout` / `disconnect` / `error` / `rejected` / `accepted-elsewhere` / `admin`).
- **Group voice calls (mesh)**: uplink `call.group.join {callId, convId, mediaType:"audio"}` (group conversations only; one call per conversation; max 32 members; closes automatically after 60s with a single participant), `call.group.leave`, `call.group.offer/answer {callId, toUserId, sdp}`, `call.group.cand {callId, toUserId, candidate}`, `call.group.relay {callId}`, `call.group.invite {callId, toUserId}`; downlink `call.group.state {callId, convId, mediaType, members:[{userId,nickname,avatar?}]}`, `call.group.peer {callId, convId, fromUserId, peerType:"offer"|"answer"|"cand", sdp?, candidate?}`, `call.group.relay`, `call.group.ended {callId, reason?}`, `call.group.invite {callId, convId, convName, inviterId, inviterName, mediaType}`. Each member settles quota by join duration; routes go direct → P2P → TURN with a whole-group relay switch on failure.
- **State & multi-instance boundary**: call state lives only in Hub memory (5-minute TTL fallback, callId dedupe, 60s no-answer timeout); a disconnect immediately ends the call / removes the member; state is **not shared across instances** (same phase-two boundary as presence).
- **Admin call management**: `GET /api/admin/call/connections` (connection details incl. `protocol/port/candidateType/relayKind`), `POST /api/admin/call/drop-conn {callId, userId, message?}` (single: ends a direct call, removes a group member), `POST /api/admin/call/drop {scope:"all"|"audio"|"video", message?}`, `GET /api/admin/call/stats`, `GET/PUT /api/admin/users/:id/call-quota`; dropped users receive `call.ended{reason:"admin"}` (or group state change) plus a `notice` with the admin message. See ops manual §2 and `docs/ops/语音视频通话服务器配置.md`.

#### 3.3.2 Agent streaming frames (P0)

- Uplink:
  - `{"type":"agent.invoke","convId","agentId","clientMsgId","content"}`: first runs the normal `chat` checks (member/mute/profanity/length), persists and broadcasts the invoker's prompt message, then starts the run. `clientMsgId` is the prompt's idempotency key; retries replay the existing prompt/run state without calling the model again.
  - `{"type":"agent.cancel","convId","runId"}`: the invoker or a group owner/admin may cancel; a partial reply that has not been persisted is dropped, the run is marked `canceled` and audited.
- Downlink (broadcast to all conversation members):
  - `agent_start {convId, runId, agentId, clientMsgId, seq:0, startedAt}`
  - `agent_delta {convId, runId, seq, text}`: `seq` starts at 1 and is monotonic; the server coalesces per 250ms/512B, writes `agent_run_events` and then broadcasts; clients dedupe by `(runId, seq)`.
  - `agent_end {convId, runId, messageId, seq, endedAt}`: success only; the final reply is persisted as a normal message and broadcast in a `message` frame.
  - `agent_error {convId, runId?, agentId?, clientMsgId?, seq?, messageId?, reason}`: a missing `runId` is an invoke-level failure (no run: AI unconfigured / non-member / unbound / E2EE / rate-limited); a present `runId` is a run-level failure, cancel or timeout, with `seq` as the last broadcast delta and `messageId` only when a partial reply was saved.
- Reconnect: the client calls `GET /api/conversations/:id/agent-runs?limit=20` to find `status=running`, then fetches remaining events with `afterSeq`; live and replayed frames merge by seq. The final reply is also recoverable through the normal `afterId` cursor.
- Agent reply messages use `senderKind="agent"`, `senderId=0`, and a `senderAgentId/Name/AvatarColor` snapshot; the `message` frame's `from` adds `kind/agentId/nickname/avatarColor`. Agent output is untrusted text and never rendered with `v-html`.
- Maintenance mode, bans and `token_version` checks apply to these frames exactly like other frames; `agent.invoke` does not bypass `checkConnState`.

#### 3.3.3 Agent tool and approval frames (P1)

- Uplink `{"type":"agent.approve","convId","approvalId","decision":"approve"|"reject"}`: only the invoker or a group owner/admin may decide; the decision is persisted before waking the run, and repeated clicks are idempotent.
- Downlink `agent_tool_call {convId, runId, approvalId?, tool, risk:"read"|"write"|"external", argsSummary, seq}`: read-only tools omit `approvalId` and run automatically; write/external tools carry `approvalId` and wait for a human decision.
- Downlink `agent_approval {convId, runId, approvalId, status:"pending"|"approved"|"rejected"|"timeout"|"canceled", expiresAt?, seq}`: `pending` renders the approval card; terminal states are broadcast by the run side.
- Approval expires after 2 minutes. Timeout/cancel marks the tool result as not approved and continues the model loop; the tool itself never executes. Rejection/timeout leave no external side effects.
- Tool events (`tool_call` / `approval` / `tool_result`) share `agent_run_events` with text deltas; replay restores approval cards by `(runId, seq)`. Tool results are handled as untrusted text like user messages.
- **WASM sandbox tool**: `sandbox_echo` (risk=external) runs in the standalone `agentd` after approval; the server only sends `{tool,input}` and never loads user code. agentd loads `<tool>.wasm` from `AGENTD_WASM_DIR`, passes arguments via WASI stdin/stdout, and enforces memory/timeout/concurrency/output caps. Without `AGENTD_ADDR` it returns "agentd not configured".
- **MCP external tools**: `MCP_SERVERS` JSON (≤64KB) discovers tools at startup via `initialize` + `tools/list`; the model sees `mcp_<server>_<tool>`, and every MCP tool is `external`/`write` risk and requires approval. Each server must configure `allowedHosts`; both the first hop and redirects are rechecked, so domains outside the whitelist are rejected 100%. An unavailable MCP server is skipped without affecting built-in tools.

## 4. Data Model & Validation

All tables (… e2ee_protected_urls / agents / … / agent_workflows / call_quota / server-plugin tables) — structures in design doc §5 and `server/migrations/`; here only validations and key indexes.

| Field | Rule |
|---|---|
| username | 3–20, `^[a-zA-Z0-9_-]+$`, unique, unique index |
| password | 6–72 chars (the cap comes from bcrypt's 72-byte limit; the algorithm is now Argon2id, but the rule is kept unchanged so existing accounts can still type their current password — over-length still returns 400) |
| nickname | 1–20, non-empty after trim |
| email | ≤254, nullable; unique when non-empty |
| avatar_color | server derives from a 10-color palette by id modulo |
| group name | 1–30 |
| content | `text`: 1–`chat.maxMessageLength` chars (by rune, configurable 100–5000 in the admin console, default 1000); `image`/`audio`/`sticker`/`video`: a URL of ≤1000 chars that must fall under an address recognized by `Storage.Owns()` (no external links); `chatcard`: snapshot JSON of ≤12000 chars / ≤60000 bytes (`{v:1,title,items:[{n,t,m,c}]}`, 1–20 items) |
| msg_type | ≤32, `^[a-z0-9_-]+$`; defaults to `text`; built-in `text`/`image`/`audio`/`sticker`/`video`/`chatcard`/`call` (call record written by the server), everything else is a plugin custom type |
| Call quota | `call_quota(user_id, period CHAR(7), used_seconds, video_used_seconds, limit_minutes, updated_at)`, PK `(user_id, period)` (migrations 0050–0052); voice usage in `used_seconds`, video usage in `video_used_seconds`; `limit_minutes` 0 = site default, -1 = unlimited, positive = per-user voice monthly cap; admins / owners exempt; site quota 0 = unlimited |
| Call record | Written on call end (answered, ≥1s) into `messages`: `msg_type=call`, `content` snapshot `{peerId, mediaType, seconds, callerName}`, sender is the caller; server-generated `client_msg_id` (`call` + 32 hex chars from the UUID); excluded from profanity / plugin render / search |
| uploaded file | size caps configurable in the admin console (defaults 8 / 5 / 2 / 20 / **30** MB for image / audio / sticker / group file / video, video 1–100); **the real type comes from the file header** (image/jpeg,png,webp,gif; audio/webm,ogg,mpeg,mp4,wav; video/mp4,webm,quicktime,x-m4v — the mp4/mov family is detected by `ftyp` brand fallback, pure-audio m4a is rejected); filename is a 128-bit random value |
| recall | only the sender, within `chat.recallMinutes` minutes (configurable 0–60, **0 = recall disabled**); persisted together with `recalled_at` (server time) and broadcast in the `recall` frame |
| edit | only the sender, within **5 minutes** of creation, on a non-recalled `text` message; the new body is validated against `chat.maxMessageLength` and sensitive words; `edited_at` is written and broadcast in the `message_update` frame |
| registration | governed by the `site.allowRegister` switch (off → 403) and `site.requireInviteCode` (on → a valid invite code is required, consumed atomically with a conditional UPDATE, and the quota is refunded automatically if registration fails); the first registered account automatically becomes site admin |
| email change | separate from registration verification: `POST /api/me/email-code` sends a code to the new address (purpose=`change_email`), and `PATCH /api/me` stores it and sets `email_verified=true` only after successful consumption. Storing on a uniqueness check alone would let anyone grab someone else's address (the real owner's later registration/binding gets 409, and reset links go to the wrong person) |
| email verification | a code is **required** only when all three hold: `site.requireEmailVerify` (on by default) + SMTP available + not the first account: registration must carry `email` + a 6-digit `emailCode` (valid 10 minutes, one-time, 60-second cooldown per email, invalidated after 5 consecutive wrong attempts). **The email itself is required and stored as soon as the switch is on** (the first account stores it too, with `email_verified=false`), otherwise that account could never use "forgot password". **When SMTP is unconfigured there is no silent degradation any more**: except for the first account (deployment bootstrap exemption) it returns 503 "Site requires email verification but mail service is not configured, please contact the site admin", preventing bulk registration that bypasses the site policy; enabling the switch in the admin console while SMTP is unconfigured is rejected with 400 |
| login lockout | accumulates failures per account according to `security.loginMaxAttempts` (0 = disabled); reaching the threshold locks for `security.loginLockMinutes` minutes (429); correct credentials clear it; **does not reveal whether the account exists** (the error text is constant) |
| favorites | must be a member of the conversation the message belongs to; favoriting the same message repeatedly is idempotent |
| group size | `chat.maxGroupMembers` (configurable 2–2000, default 200); the capacity check and the insert happen in the same transaction |
| reply `replyToId` | the target message must exist and **belong to the same conversation** (otherwise another conversation's content could be quoted, leaking it); the summary is truncated to 60 chars server-side |
| forward `forwarded` | a marker flag only; content and msgType are copied from the original message, and `image/audio/sticker/video` must still pass the "this site's storage" check |
| merged forward `chatcard` | the snapshot JSON must be well-formed (v=1, 1–20 items); title / nickname / body are each checked against sensitive words (the plain-text branch only checks the whole string and would miss JSON fields), and media `c` inside the snapshot must also pass `Storage.Owns()`; otherwise an error frame "聊天记录内容不合法，请减少选中消息后重试" is sent. The search endpoint excludes this type so JSON keys don't pollute the ngram fulltext index |
| upload `kind` | `image`(≤8MB) / `audio`(≤5MB) / `sticker`(≤2MB) / `file`(≤20MB) / `video`(≤30MB); **the real type is always determined from the file header**, MIME has `; charset=` stripped before the whitelist lookup; when video container sniffing is inconclusive it falls back to the `ftyp` brand / Matroska magic |
| group file type whitelist | pdf / zip(docx,xlsx,pptx containers) / txt / json / jpeg / png / webp / gif. **html and svg are excluded** — browsers render them as pages, which amounts to same-origin execution of the uploader's script |
| @ `mentions` | keep only "real members + deduplicated + excluding the sender + at most 20"; the mentioned user's inbox gets `mention_unread=1`, cleared on read |
| block / report | can't block yourself; blocking blocks direct chats and friend requests in both directions. Reporting requires being a conversation member, reason 1–200 chars, once per person per message, recalled→422 |
| self-only delete | writes `message_deletions`, affecting only my own queries / pagination / favorites; if unread and not yet read, unread-1 |
| group invite link | token = crypto/rand 16-byte hex (32 chars); validity 0–30 days (0=permanent); expired / revoked means 404 |
| Web Push | when VAPID is unconfigured `enabled=false` and all pushes are silently skipped; endpoints returning 410/404 have their subscription deleted |
| online update | `role=admin` only; `WEB_UPDATE=false` disables it entirely; the commands and URLs are fixed, no user input accepted; every trigger writes the audit `web_update` |
| automatic update | active only when `AUTO_UPDATE=true` (**default off** `false`) + systemd-managed deployment; checks GitHub Releases on the selected channel every `AUTO_UPDATE_INTERVAL` minutes (default 30, minimum 5) and reuses `Updater.Start()`; first check waits one full interval after startup, `busy` skips the round; the site owner can toggle it in the admin console with their current password (`PUT /api/admin/update/auto` requires the password, `DELETE /api/admin/update/auto` does not; legacy `POST /api/admin/update/auto/enable` / `auto/disable` kept for compatibility); the preference persists to `DATA_DIR/logs/update-auto`, the channel preference to `DATA_DIR/logs/update-channel`, both survive restarts; every trigger writes the `auto_update` audit (`admin_id=0`, `ip=system`). State is returned in `update/status.auto`: `{enabled,available,channel?,intervalMin,lastCheck?,lastTag?,upToDate,result?,lastError?,nextCheck?,triggeredTag?,skipReason?}` |
| client_msg_id | UUID (≤36), unique index `(conversation_id, client_msg_id)` |
| messages indexes | `conversation_id` (cursor pagination), `(conversation_id, client_msg_id)` unique, `sender_id` (admin stats by sender, migration `0021`); `content` is widened to `TEXT` in migration `0023`, supporting up to 5000 chars in the admin console |
| Agent name | 1–30 chars, non-empty after trim; unique per `owner_id` (`uk_agents_owner_name`) |
| Agent systemPrompt | ≤4000 chars; owner-only, never sent to other conversation members |
| Agent quotas | `rate_per_min` 1–60 (default 6), `daily_limit` 1–10000 (default 200), `max_tokens` 128–8192 (default 2048); out of range → 400 |
| Agent binding | only Agents you created; repeated binding is idempotent; members may invoke a bound enabled Agent; unbinding keeps history |
| Agent run | unique `(conversation_id, trigger_message_id)`, at most one run per prompt; `last_seq` and `agent_run_events` advance in one transaction |
| Agent messages | when `messages.sender_kind='agent'`, `sender_id=0` and `sender_agent_id` is set; unread counting matches normal messages |
| Agent audit | one row per run start/end/failure/cancel; only sha256 of prompt/reply, never the text; from P1 a `prev_hash`/`hash` chain per Agent is appended under a row-locked head |
| Agent output | treated as untrusted: interpolation only, no `v-html`; not routed through trusted chat-card/media channels |
| Agent tool approval | `write`/`external` tools must create an `agent_approvals` row and be approved by the invoker or a group owner/admin; `read` runs automatically; approvals expire after 2 minutes and rejection/timeout does not execute; argument snapshots are visible only to approvers/owner |
| Agent workflow | `name` 1-30 unique per owner; `interval_minutes` 5-10080; the scheduler claims due rows every 30s with `SKIP LOCKED` and immediately advances `next_run_at`; a job sends one prompt as the owner and starts a run; write tools without approval time out and do not execute |
| friends | unique index `uk_friends_pair (user_id, friend_id)` (migration 0025); the same pair may hold two opposite-direction rows, but the same direction can't repeat. On accepting a friend the reverse row uses an upsert, so mutual applications don't collide on the index. Also `idx_friends_friend_status (friend_id, status)` (migration 0031) serves reverse lookups by `friend_id` |
| email_codes | unique index `uk_email_codes_email_purpose (email, purpose)` (migration 0025); sending a code locks the row inside a transaction and resets the single row in place, so the cooldown can't be bypassed |
| plugin file | ≤1MB; manifest is the code's first `/* {...} */` JSON comment: name 1–30, version `^\d+\.\d+\.\d+$`, permissions ⊆ the ten in §SDK (`message:read/send/render`, `ui:panel/actions/host/theme`, `conv:read`, `storage`, `net`), allowedHosts each a valid domain (supports `*.suffix`), ≤20 entries. **TypeScript is supported**: with `?lang=ts` or a URL ending in `.ts` it is transpiled to ES2020 with esbuild before storing, **syntax errors return 400 with the line number**; the manifest is parsed from the source |
| pagination | page≥1, pageSize 1–100 default 20; limit 1–50 default 30; beforeId/upToId positive integers |
| ban days | 0–3650 integer |

The SDK object injected by the host is named `api`, so plugin code calls `api.request(url, opts)` (typed as `McApi`); `mc.request` refers to this same method.

Idempotency & consistency:
- Direct-chat creation goes through `EnsureSingle`: duplicate check / conversation creation / member add / inbox initialization inside one transaction; the `conversations.direct_key` unique index guarantees only one side wins under concurrency, and the losing side rolls back and reuses the existing conversation (migration 0024, legacy direct chats have `direct_key=NULL`)
- `user_conversations` is initialized on conversation creation / group join (last_message synced to the latest, unread=0, no retroactive history)
- The DB is the single source of truth for unread counts; failed WS pushes never roll back

## 5. Error Codes

HTTP status + `{"error": "<Chinese message>"}`. Messages are shown to users directly — human-readable, no stack traces.

| Status | Meaning | Fixed/common messages (English rendering / original Chinese shown to users) |
|---|---|---|
| 400 | Validation failure | Specific, e.g. "Group name can't exceed 30 chars" (`群名称不能超过 30 个字`) |
| 401 | Not logged in / token invalid | "Session expired, please log in again" (`登录已失效，请重新登录`) — **the frontend clears the token and jumps to login on any 401** |
| 403 | Logged in but no permission | "Not allowed" (`无权执行此操作`), "Plugin taken down by the admin" (`插件已被站长下架`) |
| 404 | Not found | "Conversation not found" (`会话不存在`), "User not found" (`用户不存在`), "Plugin not found" (`插件不存在`) |
| 409 | State conflict | "Username already taken" (`用户名已被占用`), "Already friends or pending" (`对方已是好友或申请中`), "Already in this group" (`你已在群中`), "Email already bound" (`邮箱已被绑定`) |
| 413 | Payload too large | "Plugin file exceeds 1MB" (`插件文件超过 1MB`) |
| 422 | Business rule violation | "Can't add yourself as a friend" (`不能添加自己为好友`), "Over 2 minutes, can't recall" (`超过 2 分钟，无法撤回`), "Owners must transfer before leaving" (`群主不能退群，请先转让`), "Can't remove the owner" (`不能移除群主`), "Reset token invalid or expired" (`重置令牌无效或已过期`) |
| 429 | Rate limited | "Too many requests, try again later" (`操作过于频繁，请稍后再试`) |
| 500 | Internal error | "Server hiccup, try again later" (`服务器开小差了，请稍后再试`) — the real cause only goes to logs |

> The backend returns these messages in Chinese; the frontend's `i18n/errors.ts` maps them to English by exact message text, unmapped ones pass through.

## 6. Auth & Permissions

- JWT: HS256, secret ≥32 bytes (`JWT_SECRET`), claims `{uid, tv, sid, iat, exp}`, valid 7 days; `sid` is a 128-bit random session ID, recorded lazily on the first Auth / WS handshake, used for session lists and single-device revocation
- CORS: `Access-Control-Allow-Origin` is echoed only for origins in the `FRONTEND_URL` whitelist (exact match, never `*`, because credentials are used), with `Access-Control-Allow-Credentials: true` and `Vary: Origin`; `OPTIONS` preflight returns 204
- Client identity: authenticated requests may send `X-Client-Platform` / `X-Client-Type` / `X-Client-Version` (≤32 chars, invalid values ignored); the first request of a `sid` records them, later requests only refresh `lastSeenAt`. Default `platform=web`
- Middleware order: Recover → Logger → CORS → RateLimit(per route) → JWT → Ban
- Ban middleware: checks `banned_until`; unexpired returns 403 `账号已被封禁：<原因>` (Account banned: <reason>)
- Roles: `/api/admin/*` checks `role=admin` (403); group admin ops check member-table `role=owner` (403)
- Operations that bump `tv` +1: password change (no dedicated entry this phase), password reset, admin reset, ban → all old tokens 401, WS pushes `kicked`
- WS auth: same rules as REST at handshake (`?token=` preferred, falling back to the `mc_auth` cookie when absent); **every frame** re-checks ban and `token_version` before routing (`Dispatch` → `checkConnState`); failures return an `error` frame and disconnect, no longer only checking `chat` frames
- WS Origin whitelist: the handshake checks `Origin` against `FRONTEND_URL` (comma-separated, trailing-slash & case normalized); non-browser clients without `Origin` pass (still token-protected); misses are refused (anti cross-site WebSocket hijacking)

## 7. Performance & Concurrency

- **Single-instance targets**: ≥10,000 concurrent WS; single-message end-to-end P99 <100ms (same machine); history pagination <20ms
- **Query constraints for list endpoints**: conversation-list member counts may only come from `COUNT(*) ... GROUP BY conversation_id` (never materializing member rows); group search fetches all member counts with a single `GROUP BY` (no per-group COUNT); the "does an account exist" check in `/api/site` uses a `LIMIT 1` probe rather than `COUNT(*)`, and once it observes `true` it is memoized permanently (the fact only flips false→true), so polling stops hitting the DB; `/api/site` also carries a strong `ETag` with a 2-second upper-bound serialization cache whose hit requires the config revision to be unchanged, returning 304 without a body when `If-None-Match` matches
- **Auth hot-path join**: with the session table enabled, `Auth` / `UploadAuth` / the WS connection sweep use one `JOIN user_sessions ... AND revoked_at IS NULL` query to fetch both the active session and the lightweight user row, halving the per-request SELECTs. Revocation is still verified per request (the JOIN condition); only the failure path falls back to `ByIDBasic + ActiveBySID` to preserve the distinct "user invalid / banned / session revoked" messages. `ByIDSession` skips `password_hash / avatar / avatar_thumb` like `ByIDBasic` and must not be used for Save or password checks
- **Auth concurrency coalescing (singleflight)**: concurrent `Auth` / `UploadAuth` requests for the same `uid/sid` share the in-flight lookup; the entry is deleted when the query completes (no caching of finished results, so revocation/bans still apply per request). Each caller receives its own shallow copy of `*model.User` so the mutable struct is never shared across gin contexts. Waiters honor the request `context` and return on disconnect/timeout; the leader query uses a detached 5-second-bounded context. A media page's N concurrent `/uploads` auth checks become one "user + session" query
- **Session activity writes only**: `SessionStore.TouchOnly` performs the throttled UPSERT without reading the row back. Auth and the WS handshake previously called `Touch` and discarded the result, paying an extra SELECT on every touch (~167 queries/s at 10k online with the 60s throttle)
- **WS handshake does one lightweight JOIN**: the handshake uses `ByIDSession` to fetch the active session plus the lightweight user row in one query, instead of `ByID` reading the full row (`password_hash` / `avatar` MEDIUMTEXT); only the failure path falls back to preserve the distinct error messages
- **WS sweep reuses one lookup per round**: `sweepConns` memoizes `loadConnState` by `(uid, sid, tv)` within a single sweep, so a user's multiple connections share one decision and no longer multiply the sweep query
- **WS member/audience cache singleflight**: `MemberUserIDsCached` and `relatedUsers` coalesce in-flight lookups for the same key on a cache miss (the entry is removed when the query finishes; finished results are not cached), so large-group fan-out or an invalidated cache no longer issues duplicate member/friend queries
- **Upload static files serve in one open+stat**: `/uploads` opens and stats the file once, then hands it to `http.ServeContent` for Range/206, If-Modified-Since, If-None-Match/304 and HEAD; HEAD goes through a body-discarding writer as an extra guarantee, and the old path did about three `stat` calls plus one `open` per request
- **Conversation-list deletion check**: self-deleted and admin-deleted flags are returned together with the preview content via one `LEFT JOIN message_deletions`, reducing the normal `/api/conversations` path from 6 to **4 queries** (a fallback preview query is added only when the last message is actually deleted)
- **Outbox batching**: the worker claims a batch (50) with one `SELECT ... FOR UPDATE SKIP LOCKED` that returns full rows (no separate id lookup, update, then event reload), prefetches all messages with one `IN` query, attaches reply summaries once, and confirms with a single `DELETE ... IN`; a batch costs about **4–5 round-trips**. Failures still back off per event; ordering follows Claim's ascending id, and delivery remains at-least-once; reclaiming an expired lease counts as a failed attempt (`attempts+1`, moving to the `failed` dead-letter list at the limit instead of being reclaimed forever). `DispatchNow` (no-outbox degraded/integration-test path) reuses the caller's persisted message instead of reloading it by id, and only queries the reply summary when the message has a quote
- **Offline push subscription batching**: a batch's offline recipients are deduplicated and queried in chunks of 1000, so subscription lookups drop from one `IN` per message to a few per batch; no Web Push configured or all recipients online means zero queries
- **Config reads**: `SettingStore.Ops()` returns a parsed cached snapshot (`atomic.Pointer`); `Save/Invalidate` must invalidate that cache too, otherwise config changes don't take effect immediately
- **Streaming uploads + quota cache**: multipart segments stream straight to the storage layer (local: temp file + atomic rename; S3: write a temp file first, then PutObject with the known length); the local quota check uses a **60s TTL cache + incremental accumulation on successful uploads**, no longer `filepath.Walk`ing the whole directory on every upload
- Hub uses 64 shard locks by **userID** (`shards[uid%64]`); `userID -> []*Client` multi-device online, reference-counted offline. Sharding by user keeps one user's devices in the same shard, so each delivery locks only one shard
- Per-connection send channel 256 buffered + 10s write timeout; full buffer = disconnect (slow consumers kicked); read/write pumps separated
- Group member cap `chat.maxGroupMembers` (2–2000, default 200; validated atomically with `SELECT ... FOR UPDATE` inside the join transaction)
- Rate limiting (in-memory token buckets or Redis, per-key buckets): login/register/forgot **10/min per IP**; messages **20/min per user**; plugin installs **5/min per user**; media uploads **10/min per user**; email-change verification codes **5/min per user**
- History pagination only via `(conversation_id, id)` cursors, **OFFSET forbidden**
- Compression: REST `gin-contrib/gzip` fixed at level 1 (BestSpeed; measured 126µs vs 444µs at the default level 6 on 29 KB JSON, only 558 extra bytes; static assets are pre-compressed by nginx and bypass this middleware); WS `permessage-deflate` toggleable (default off)

## 8. Logs & Monitoring

- `slog` JSON **dual channel**: stdout + `LOG_DIR/app-YYYYMMDD.log` (default `logs/`, daily rotation, append-only); level `LOG_LEVEL` (default info); fmt.Println forbidden
- **Retention**: `LOG_RETAIN_DAYS` (default 15); cleaned once at startup then checked hourly; only deletes `app-*.log` files whose filename date expired — never anything else
- Request logs (middleware): `request_id, method, path, status, duration_ms, uid, ip`; leveled by result (5xx→error, 4xx→warn, slow >500ms→warn with `slow`). `request_id` is also returned in the `X-Request-Id` response header; a valid upstream value (`^[A-Za-z0-9._-]{8,64}$`) is reused, otherwise a 32-hex-char random ID is generated — upstream values containing newlines or quotes are replaced to prevent log injection
- Security event logs (warn): login failures (username+IP, never passwords), banned login refusals, rate-limit hits (key/path/ip), WS Origin refusals, WS handshake failures (bad/expired tokens/bans), admin ban/reset/global-takedown
- Key business logs (info): register, login success, friend apply/accept/reject/delete, conversation create/join/leave/rename/kick/transfer, plugin install/upgrade/enable/uninstall, message recall, WS connect/disconnect
- Message persistence (debug): conv/msg/sender/type/length, **never the content**
- Slow queries: GORM `SlowThreshold=200ms` logs a warning
- panics: Recover middleware → 500 + error-level with stack
- Health check `GET /api/health`, no auth; liveness `GET /api/livez` (no dependencies) and readiness `GET /api/readyz` (DB ping + 5-minute outbox backlog threshold) are also unauthenticated
- Agent SLO: `modernchat_agent_slo_runs_total{status}` / `run_duration_seconds` (histogram) / `first_token_seconds` (histogram) / `tool_calls_total` / `approvals_total` — process-local atomics with no high-cardinality labels.
- Prometheus: `GET /api/metrics` exports per-route request counts, online count and Outbox backlog / dispatch metrics; `Authorization: Bearer <token>` is required when `METRICS_TOKEN` is non-empty. Duration metrics (outbox dispatch, Agent run, first token) are histograms with `_bucket{le}` series usable through `histogram_quantile` for P95/P99; the `_sum` / `_count` names keep the old convention. A route-level histogram `modernchat_http_request_duration_seconds{method,path}` is also exported (`path` is the route template; series are capped at 512 and over-limit requests are counted in `modernchat_http_latency_dropped_series_total`).

## 9. Config & Deployment

`.env.example` (every key commented):

```
PORT=8080
GIN_MODE=release            # debug|release
DB_DSN=user:pass@tcp(127.0.0.1:3306)/modernchat?charset=utf8mb4&parseTime=True&loc=Local
JWT_SECRET=                 # ≥32 bytes; refuses to start unset in release mode; dev generates randomly with a warning
FRONTEND_URL=http://localhost:5173   # comma-separated; WS Origin + CORS whitelist + recovery-link prefix
                                    # list every client origin (e.g. http://localhost:1420, http://10.0.2.2:5173)
MIN_CLIENT_VERSION=                  # minimum client version (e.g. 0.2.0); probed by /api/client/version, empty = no limit
TRUSTED_PROXIES=127.0.0.1,::1        # trusted reverse proxies; explicit empty string = trust no proxy
LOG_LEVEL=info
LOG_DIR=logs
LOG_RETAIN_DAYS=15
DATA_DIR=data               # upload directory; BACKUP_DIR defaults to <DATA_DIR>/backups
MIGRATE=false               # true = run migrations/ at startup (prod)
PLUGIN_MAX_SIZE=1048576
# Server-side AI / Agent gateway (OpenAI-compatible; enabled only when BASE_URL + API_KEY + MODEL are all set)
AI_BASE_URL=                # full chat/completions URL, e.g. https://api.openai.com/v1/chat/completions
AI_API_KEY=
AI_MODEL=gpt-4o-mini
AI_TIMEOUT_SECONDS=60
AI_ALLOW_PRIVATE=false      # allow private endpoints (local Ollama, etc.)
# Agent WASM tool sandbox (standalone agentd; empty ADDR disables sandbox tools)
AGENTD_ADDR=                # e.g. 127.0.0.1:8091
AGENTD_TOKEN=               # shared Bearer token between server and agentd
AGENTD_TIMEOUT_SECONDS=15
# MCP external tool sources (JSON; each server must set allowedHosts, risk defaults to external)
MCP_SERVERS=
METRICS_TOKEN=              # non-empty makes /api/metrics require Bearer
BACKUP_INTERVAL_HOURS=0     # 0 = scheduled backups off
BACKUP_RETAIN=7
MYSQLDUMP_PATH=mysqldump
WEB_UPDATE=true             # site-admin online update switch
AUTO_UPDATE=false           # automatic update switch (default off; systemd-managed only, follows update channel, admin-toggleable)
AUTO_UPDATE_INTERVAL=30     # check interval in minutes (minimum 5)
RELEASE_API_URL=            # release update source: GitHub latest formal Release API (written by install.sh);
RELEASE_DL_URL=             # when both are empty, derived from RELEASE_REPO_GITHUB (or the default official repo)
RELEASE_REPO_GITHUB=        # repo hosting the releases (owner/repo, optional)
GITHUB_TOKEN=               # GitHub API token (optional, avoids the 60/hour anonymous limit)
VAPID_PUBLIC_KEY= VAPID_PRIVATE_KEY= VAPID_SUBJECT=mailto:admin@localhost
# Redis optional: when set, rate limits share a quota (multi-instance); on failure falls back to memory
REDIS_ADDR= REDIS_PASSWORD= REDIS_DB=0
# Mail optional; without it, forgot sends nothing and tokens are never logged
SMTP_HOST= SMTP_PORT= SMTP_USER= SMTP_PASS= SMTP_FROM= LOG_RESET_LINK=false
MAIL_PROVIDER=smtp             # smtp | api | ses
MAIL_API_URL= MAIL_API_KEY=    # api: generic JSON delivery URL + Bearer
MAIL_SES_SECRET_ID= MAIL_SES_SECRET_KEY=   # ses: Tencent Cloud credentials
MAIL_SES_REGION=ap-hongkong   # ses region (default Hong Kong; use ap-guangzhou for mainland China)
MAIL_SES_TEMPLATE_ID=         # verification code template ID (vars: code/minutes/email/username/year); empty = Simple
MAIL_SES_RESET_TEMPLATE_ID=   # password reset template ID (vars: token/minutes/email/username/year); empty = Simple
# Site & E2EE (optional; admin console values take precedence)
SITE_URL=                   # {{siteUrl}} placeholder in mail templates; falls back to first FRONTEND_URL
E2EE_MASTER_KEY=            # escrowed E2EE master key (32-byte base64/hex; derived from JWT_SECRET when unset)
E2EE_MASTER_KEY_PREVIOUS=   # previous master keys for rotation (comma/semicolon/whitespace separated)
# Voice / video calls (admin call settings take precedence over env)
STUN_SERVER=                # default public STUN; multiple STUN servers can be set in admin
TURN_SERVER= TURN_USER= TURN_PASS=          # static TURN relay (all three required)
VOICE_GW_URL= VOICE_GW_SECRET=              # voice credential gateway (short-lived TURN credentials)
SFU_URL=                    # video SFU WebSocket URL (e.g. wss://video.example.com/websocket; must share JWT_SECRET signing)
```

- Startup: read env (JWT/frontend-origin validation) → connect DB (10 retries × 2s) → run `migrations/` if `MIGRATE=true` else AutoMigrate → start WS Hub → listen
- Graceful shutdown: on SIGTERM drain WS writes within 10s, close HTTP
- Nginx: `/api` proxies to `:8080`; `/ws` with `Upgrade/Connection` headers, `proxy_read_timeout ≥ 300s` (`deploy/nginx.conf.example`; container version `deploy/nginx.compose.conf`)
- One-command environment: repo-root `docker-compose.yml` (MySQL 8 + backend, starts after healthcheck, `MIGRATE=true`)
- Upgrade: `scripts/update.sh` auto-detects the deployment form — release builds download and verify the replacement, source builds `git pull` then build locally; defaults to blue-green hot swap; builds inject the version for `/api/version` verification

## 10. Deliverables

### 10.1 Layout

```
server/
├── cmd/server/main.go     # entry: config → db → hub → router → graceful shutdown
├── cmd/agentd/main.go     # standalone Agent WASM tool sandbox process (HTTP + AGENTD_TOKEN)
├── cmd/wsbench/main.go    # 10k-connection WS baseline tool
├── internal/
│   ├── config/            # env parsing & defaults (incl. JWT/frontend-origin validation)
│   ├── version/           # build version (ldflags, GET /api/version)
│   ├── model/             # GORM models + response views
│   ├── store/             # data access + RunMigrations (golang-migrate) + secretbox + Redis + outbox
│   ├── api/<domain>/      # HTTP transport: auth/admin/chat/plugin/upload/site/user/migrate
│   ├── httpx/             # shared HTTP helpers (fail/bind/parse/validate/notifier)
│   ├── middleware/        # logger / jwt / ban / admin / limiter / maintenance / guard / cors
│   ├── ws/                # hub(64 shards) / serve / dispatch / presence / outbox / agent / call
│   ├── agentd/ agenttool/ # WASM sandbox client / Agent tool registry
│   ├── mcp/ cluster/      # MCP Streamable HTTP client / cross-instance event bus
│   ├── plugin/ serverplugin/ # user plugin manifest/transpile/SSRF + server plugin runtime
│   ├── service/ bounded/  # mailer / storage / push / backup / updater / bounded async queue
│   ├── logx/ metrics/     # log rotation / Prometheus
│   └── router/            # all routes and middleware wiring
├── migrations/            # 0001_init … 0052_call_quota_video (up/down SQL, ExpectedVersion=52)
├── tests/integration/     # integration tests (//go:build integration)
├── Dockerfile             # multi-stage build (incl. migrations)
├── .env.example
└── README.md              # runbook (deps/config/migrations/tests/upgrades)
```

Repo-root `deploy/` (dual nginx configs), `scripts/` (install / package-release / update / uninstall / coverage), `plugins/examples/` (example plugin), `docker-compose.yml`, `website/` (official site) — see the root README.

Tests share directories with the code under test as `*_test.go`; cross-process integration tests carry `//go:build integration`.

### 10.2 Test requirements

- **Unit tests** (covering service / store key queries / handler validation & permission branches / plugin manifest & SSRF rejection rules): core packages (service, handler, plugin, ws shard routing) line coverage **≥70%** (`go test -cover`)
- **Integration tests** (`-tags integration`, Docker MySQL): register→login→create conversation→send→WS frames→read→recall→unread consistency, full chain
- **Concurrency cases**: 100 concurrent clients lose no messages; concurrent resends of one `client_msg_id` persist exactly one row
- `go vet ./...` and `gofmt` zero warnings

### 10.3 Documentation requirements

- `server/README.md`: deps, Dockerized MySQL, migrations, run, integration steps, version injection & upgrades
- `.env.example`: every key commented
- `migrations/`: header notes the rollback path
- User custom avatars: `migrations/0002_user_avatar` (`users.avatar` MEDIUMTEXT, stores the frontend-compressed data URL)
- `scripts/update.sh`: auto-detects release/source mode (supports `--cold`, `--no-restart`, `RESTART_CMD`)

### 10.4 Acceptance criteria (Definition of Done)

1. Every endpoint called in `web/src/core/network/endpoints/` (barrel `index.ts`) works and its response shape matches §3 of this document item by item (integration checklist checked off)
2. WS frames match `web/src/types/proto.ts` field for field; heartbeat / reconnect / kicked verified on the real frontend
3. First registered user role=admin; after a ban their REST is all 403 and WS receives kicked
4. `client_msg_id` resends create no duplicates; unread & read receipts behave consistently on both ends
5. Recall is sender-only, within `chat.recallMinutes` (default 2 minutes, 0=disabled); recalling an unread message decrements the peer's unread
6. §7's rate limits are effective and return 429
7. URL install rejects private / loopback / non-http(s) / oversized bodies (with tests)
8. `go test ./...` all green (incl. `-tags integration`)
9. Same-name upload upgrades in place (`id` unchanged, `X-Plugin-Updated: true`; when `permissions` / `allowedHosts` change, `X-Plugin-Perms-Changed: true` plus a `plugin_update` audit row); after a site-admin global takedown, code serving for that plugin returns 403
10. WS handshake refuses non-whitelisted Origins; `GET /api/version` returns the injected build info
