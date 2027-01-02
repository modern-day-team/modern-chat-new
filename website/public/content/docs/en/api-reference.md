# ModernChat API Reference

> The integrator's manual: every REST + WebSocket endpoint, parameters, responses and errors.
> This is the integration view of the contract in `docs/backend/后端需求规格.md` §3 — semantics and validation rules defer to the requirements spec;
> field types match `web/src/types/proto.ts` exactly (shared front/back contract).
> Last updated: 2026-12-17 (added E2EE, Agent runtime & workflows, outbox dead-letter replay, latest WS frames)

---

## 1. Conventions

| Item | Convention |
|---|---|
| Base URL | Same-origin `/api` (the SPA may sit under `/app/` but the API stays at the site root); WS at same-origin `/ws` |
| Field naming | JSON is always **camelCase** |
| Time | ISO8601 UTC (e.g. `2026-10-24T08:30:00.123Z`) |
| Success responses | Return the business body directly — **no `{code, data}` envelope** |
| Error responses | Uniform `{"error": "<Chinese message>"}` (see §9 error codes) |
| Auth | `Authorization: Bearer <JWT>`; login / WS handshake also set a same-origin `mc_auth` HttpOnly cookie (static `/uploads` relies on it; REST may use it too) |
| JWT | HS256, claims `{uid, tv, iat, exp}`, 7-day validity; a `tv` (token_version) change invalidates every device |
| Empty lists | Return `[]`, **never `null`** |
| Pagination | Message history uses the `(conversation_id, id)` cursor (`beforeId`/`afterId`), never OFFSET; admin lists use `page`/`pageSize` |

**Unauthenticated endpoints**: `auth/register`, `auth/login`, `auth/forgot`, `auth/reset`, `auth/logout`, `auth/migrate-login`, `auth/sso/*`, `site`, `invite/:token` (GET), `health`, `version`; `metrics` requires a Bearer token when `METRICS_TOKEN` is set.

**Rate limits** (in-memory token buckets or Redis, bucketed by key; hits return 429):

| Scope | Limit |
|---|---|
| Login / register / forgot / SSO | 10/min per IP |
| Sending messages (WS `chat` frames) | 20/min per user |
| Media uploads | 10/min per user |
| Plugin installs | 5/min per user |
| Change-email codes | 5/min per user |
| Legacy-site migration endpoints | 120/min per IP |

---

## 2. Quick start

```bash
# 1) Sign in and get a token
curl -X POST https://site/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"alice","password":"secret"}'
# → {"token":"eyJhbGciOi...","user":{"id":1,"username":"alice","nickname":"Alice","avatarColor":"#0052d9",...}}

# 2) Call APIs with the token
curl https://site/api/conversations -H 'Authorization: Bearer <token>'
# → [ { id:7, type:2, name:"公共聊天室", unreadCount:0, ... } ]

# 3) Messages go over WebSocket (§8); uploads are multipart (§6)
```

---

## 3. Auth & account

| Method & path | Request | Response / notes |
|---|---|---|
| POST `/api/auth/register` | `{username, password, nickname, inviteCode?, email?, emailCode?}` | `{token, user}`; the first registered account becomes the owner. Register switch off→403; invite required→400; email verification required → `email`+`emailCode` mandatory, wrong code→422; verification required but SMTP unset→503 (first account exempt) |
| POST `/api/auth/login` | `{username, password}` | `{token, user}`, plus the `mc_auth` cookie; when 2FA is enabled returns only `{twofa:true, ticket, method}` and requires `/api/auth/2fa/verify`. Threshold lockout returns 429; error copy is constant and never reveals whether the account exists |
| POST `/api/auth/logout` | — | `{ok:true}`; **no auth**, clears the cookie only — does not revoke the JWT or kick WS |
| POST `/api/auth/forgot` | `{email}` | `{ok:true}` (succeeds even for unknown emails, anti-enumeration) |
| POST `/api/auth/reset` | `{token, newPassword}` | `{ok:true}`; `token_version+1` invalidates every device |
| POST `/api/auth/email-code` | `{email}` | `{ok:true, cooldownSeconds}`; same-email 60s cooldown (still 200 during cooldown, returning the remaining seconds); email already bound→409 |
| GET `/api/auth/sso/status` | — | `{enabled}`; **no auth**. When unified login is disabled, every sso endpoint below answers 404 |
| GET `/api/auth/sso/start` | `?redirect=` (site-relative) | 302 → the aggregated login center's authorize page |
| GET `/api/auth/sso/callback` | center redirect `?code&state` | verifies → links/creates the account → 302 to `/sso/callback?ticket&redirect` |
| POST `/api/auth/sso/exchange` | `{ticket}` | `{token, user}`; if 2FA is enabled returns `{twofa:true,ticket,method}` and requires `/api/auth/2fa/verify`. **No auth**, single-use ticket valid 5 minutes |
| POST `/api/auth/qr/start` | — | `{token, expiresAt, bind}`; **no auth**. Creates a QR session (5 minutes) and renders a QR pointing at `/app/qr/<token>`; also sets the `mc_qr_bind` cookie and returns `bind` for native clients |
| POST `/api/auth/qr/status` | `{token, bind?}` | `{status, token?, user?, twofa?, ticket?, method?}`; **no auth**, polls every 2.5s (rate limit 60/min). Cookie or body `bind` must match the value issued by `start`, otherwise a confirmed ticket is invalidated and returns expired. `confirmed` hands out the desktop JWT once; with 2FA enabled returns `twofa:true,ticket,method` and requires `/api/auth/2fa/verify` |
| POST `/api/auth/qr/confirm` | `{token}` | `{ok:true}`; **requires the phone's JWT**. Authorizes the desktop sign-in; invalid/expired QR→400 |
| POST `/api/auth/migrate-login` | `{token, key}` | `{token, user}`; **no auth**, one-time legacy-site migration ticket (10 minutes); on failure use the original password |
| POST `/api/auth/2fa/verify` | `{ticket, code}` | `{token, user}`; **no auth**. Two-factor second step: 6 digits = TOTP / email code (per the enabled method), 8 hex chars (dashes optional) = one-time recovery code; max 5 verification attempts per ticket |
| POST `/api/auth/2fa/email-code` | `{ticket}` | `{ok:true, cooldownSeconds}`; **no auth**, sends the second-factor email code during login (60s cooldown); does not consume the verify attempts |
| GET `/api/me` | — | `User` (own record includes email / emailVerified) |
| PATCH `/api/me` | `{nickname?, email?, avatar?, avatarThumb?, emailCode?}` | updated `User`. Changing email requires `emailCode` (sent to the new address); empty-string `email` unbinds; avatar/avatarThumb accept a dataURL (stored via current Storage, DB keeps URL) or an on-site URL, empty string clears. Nickname/avatar changes broadcast `user_change` |
| POST `/api/me/email-code` | `{email}` (new email) | `{ok:true, cooldownSeconds}`; taken by someone else→409 |
| POST `/api/me/logout-others` | — | `{ok:true}`; `token_version+1` invalidates all devices and kicks them (incl. WS `kicked`) |
| GET `/api/me/2fa` | — | `{enabled, method, email}`; the user's own 2FA status (off by default, shown in settings) |
| POST `/api/me/2fa/totp/setup` | — | `{secret, otpauthUrl}`; generates the TOTP secret (the frontend renders the otpauth QR locally / manual entry) — not enabled yet |
| POST `/api/me/2fa/totp/enable` | `{code}` | `{ok:true, recoveryCodes[]}`; verifies the 6-digit code, enables, returns 8 one-time recovery codes (plaintext shown only once) |
| POST `/api/me/2fa/email/code` | — | `{ok:true, cooldownSeconds}`; emails the enabling code to the user (60s cooldown, SMTP required) |
| POST `/api/me/2fa/email/enable` | `{code}` | `{ok:true, recoveryCodes[]}`; verifies the email code, enables |
| POST `/api/me/2fa/disable` | `{password}` | `{ok:true}`; disables (password re-auth), clearing the secret and recovery codes |
| GET `/api/me/sessions` | — | `{sessions: SessionView[]}`; list the account's active devices (platform, client type, version, IP, current-device flag) |
| DELETE `/api/me/sessions/:id` | session ID in path | `{ok:true}`; revoke the session and kick that device's WS (with a `kicked` frame) |
| GET `/api/version` | — | `{version, commit, buildTime}`; **no auth** |
| GET `/api/client/version` | `?platform=&clientType=&appVersion=` | `{version, minVersion, upgradeRequired, message?}`; **no auth**. Desktop / mobile clients probe on startup; `MIN_CLIENT_VERSION` only warns, never blocks |
| GET `/api/call/config` | — | `{enabled, iceServers:[{urls,username?,credential?}], forceRelay, forceRelayUnavailable, forceRelayReason?, sfuUrl}`; ICE / SFU configuration (TURN credentials and SFU URL only come from this authenticated endpoint). `site.callEnabled=false` → 403. When forced relay cannot obtain TURN: `forceRelay=false`, `forceRelayUnavailable=true`, `forceRelayReason` reason code (raw errors only in server logs); the client silently retries, falls back to SFU if configured, otherwise shows the reason and ends the call |
| GET `/api/call/quota` | — | `{exempt, limitSeconds, usedSeconds, remainingSeconds, unlimited, voice:{limitMinutes,usedSeconds,remainingSeconds,unlimited}, video:{...}}`; current-month per-media quota and usage (admins / owners exempt; `unlimited=true` → `remainingSeconds=0`) |
| POST `/api/call/usage` | `{seconds>0, mediaType:"audio"\|"video"}` | `{ok:true}`; reports elapsed seconds during a call (max 120 per request, unknown media treated as `audio`); settlement subtracts reported seconds |

---

## 4. Users & friends

| Method & path | Request | Response / notes |
|---|---|---|
| GET `/api/users/search` | `?kw=` (≤50) | `User摘要[]` (≤20, no email) |
| GET `/api/friends` | — | `FriendItem[]` (accepted friends, deduplicated per counterpart) |
| GET `/api/friends/requests` | — | `FriendRequestItem[]` (pending requests pointing at me) |
| POST `/api/friends/apply` | `{toUsername}` | `{ok:true}`; existing relation/request→409; blocks stop both sides |
| POST `/api/friends/handle` | `{requestId, accept}` | `{ok:true}`; accepting sets status=1 on both rows |
| DELETE `/api/friends/:friendId` | path param = **the other user's user_id** | `{ok:true}`; deletes both directions; the single conversation is kept |
| GET `/api/users/:id/block` | — | `{blocked}`; whether I blocked this user |
| POST `/api/users/:id/block` | — | `{ok:true}`; idempotent; cannot block yourself; blocks single chats and friend requests both ways |
| DELETE `/api/users/:id/block` | — | `{ok:true}` |

---

## 5. Conversations & messages

### 5.1 Conversations

| Method & path | Request | Response / notes |
|---|---|---|
| GET `/api/conversations` | — | `Conversation[]` (with peer, unread, pinned/muted/archived, mention unread) |
| GET `/api/conversations/search` | `?kw=` | `Conversation[]` (fuzzy match on type=2 group names, ≤20) |
| POST `/api/conversations/single` | `{toUserId}` (must be friends) | `Conversation`; reuses the existing pair chat (`direct_key` unique constraint prevents concurrent duplicates) |
| POST `/api/conversations/group` | `{name}` (1-30 chars) | `Conversation`; creator becomes owner |
| PATCH `/api/conversations/:id` | `{name}` | `{ok:true}`; owner only |
| PUT `/api/conversations/:id/avatar` | `{avatar}` | `{ok:true}`; owner/admin; URL must belong to this site's storage; empty string restores the default |
| DELETE `/api/conversations/:id` | — | `{ok:true}`; deletes only my inbox row — does not leave the group nor delete messages |
| PATCH `/api/conversations/:id/prefs` | `{pinned?, muted?, archived?}` | `{ok:true, pinned, muted, archived}`; personal settings, affecting only my own inbox row |
| POST `/api/conversations/:id/read` | `{upToId}` | `{ok:true}`; clears unread & mention marks, pushes a `read` frame to online members; the cursor only moves forward (GREATEST) |
| GET `/api/conversations/:id/read-cursors` | — | `{cursors: {"<userId>": <lastReadMessageId>}}`; each member's current read cursor (from `user_conversations.last_read_message_id`; members without an inbox row are omitted). Must be a member; clients backfill "read / sent" state after reconnect or restart, live updates still come from WS `read` frames |
| POST `/api/conversations/:id/clear` | `{upToId?}` | `{ok:true, clearedBeforeId}`; clears my history, message bodies are kept |

### 5.2 Members & group management (type=2 only)

| Method & path | Request | Permission / notes |
|---|---|---|
| GET `/api/conversations/:id/members` | — | `ConversationMember[]`; must be a member |
| POST `/api/conversations/:id/join` | — | `{ok:true}`; already a member→409; group full→422 |
| POST `/api/conversations/:id/invite` | `{userIds}` | `{ok:true, added}`; can only invite own friends, ≤50 per batch |
| POST `/api/conversations/:id/invite-link` | `{expiresDays:0-30}` | `{token, path, expiresAt?}`; any member may generate; 0 = permanent |
| POST `/api/conversations/:id/leave` | — | `{ok:true}`; owner cannot leave→422 |
| POST `/api/conversations/:id/kick` | `{userId}` | owner/admin; cannot kick self / the owner / other admins |
| POST `/api/conversations/:id/admin` | `{userId, admin}` | owner only |
| POST `/api/conversations/:id/mute` | `{userId, minutes:0-43200}` | owner/admin; 0 = unmute; cannot mute the owner / other admins |
| POST `/api/conversations/:id/mute-all` | `{muted}` | owner/admin; with mute-all the owner and admins can still speak |
| POST `/api/conversations/:id/transfer` | `{userId}` | `{ok:true}`; the two roles swap |
| PUT `/api/conversations/:id/announcement` | `{content}` (≤500 chars) | owner only; empty string = revoke; pushes `conv_change` to everyone |

### 5.3 Invite links (landing page)

| Method & path | Notes |
|---|---|
| GET `/api/invite/:token` | `{convId,name,avatar,memberCount}`; **no login**; expired/revoked→404 |
| POST `/api/invite/:token/join` | `{ok:true, convId, alreadyMember?}` |

### 5.4 Messages

| Method & path | Request | Response / notes |
|---|---|---|
| GET `/api/conversations/:id/messages` | `?beforeId=&afterId=&limit=` | `{messages: Message[], hasMore}`; limit defaults to 30, ≤50, ≤200 with `afterId`; history pagination is cursor-only |
| DELETE `/api/conversations/:id/messages/:messageId` | — | `{ok:true}`; "delete for me" (the counterpart still sees it); unread is decremented if not yet read |
| GET `/api/search/messages` | `?kw=&convId=&limit=` | `SearchHit[]`; without `convId` = global search (my conversations); keywords ≥2 chars use FULLTEXT ngram; recalled/deleted messages excluded |
| POST `/api/messages/:messageId/favorite` | — | `{ok:true}`; must be a member of the conversation; idempotent |
| DELETE `/api/messages/:messageId/favorite` | — | `{ok:true}` |
| GET `/api/favorites` | `?limit=1..200` | `FavoriteItem[]` (newest first) |
| POST `/api/messages/:messageId/report` | `{reason:1-200 chars}` | `{ok:true, duplicate?}`; recalled→422; one report per user per message |
| POST `/api/messages/:messageId/admin-delete` | — | `{ok:true, duplicate?}`; site admin or group owner/admin; broadcasts `message_admin_deleted` |

> Sending / recall / edit / read receipts / reactions go over **WebSocket** (§11); REST only provides queries and deletion.

### 5.5 Stickers

| Method & path | Notes |
|---|---|
| GET `/api/stickers` | `Sticker[]` (`{id,url,createdAt}`) |
| POST `/api/stickers` | `{url}`; URL must belong to this site's storage; cap 200; same URL is idempotent |
| DELETE `/api/stickers/:id` | only your own |

---

## 6. Files & upload

| Method & path | Request | Response / notes |
|---|---|---|
| POST `/api/upload?kind=image\|audio\|sticker\|file\|video` | multipart `file` | `{kind, size, url}`. Caps: image 8MB / audio 5MB / sticker 2MB / group file 20MB / video 30MB (configurable). **Real type judged from the file header** (disguised extensions→400); streamed processing; 10/min per user |
| GET `/uploads/<year>/<month>/<file>` | — | static file. **Login required** (Bearer or same-origin `mc_auth` cookie); unauthenticated→401, banned→403; unavailable to non-admins in maintenance mode; `Cache-Control: private`. In S3 mode new files are served by the bucket/CDN |
| GET `/api/conversations/:id/files` | — | `ConversationFile[]` (≤100, newest first) |
| POST `/api/conversations/:id/files` | `{name, url, size}` | `ConversationFile`; the URL must belong to this site's storage |
| DELETE `/api/files/:id` | — | `{ok:true}`; the uploader or the group owner |

Group-file type whitelist: pdf / zip / txt / json / jpeg / png / webp / gif — **no html or svg** (prevents same-origin script execution).

---

## 7. Web Push

| Method & path | Request | Notes |
|---|---|---|
| GET `/api/push/key` | — | `{enabled, key}`; `enabled=false` when VAPID is unset |
| POST `/api/push/subscribe` | `{endpoint, p256dh, auth}` | `{ok:true}` |
| DELETE `/api/push/subscribe` | `?endpoint=` | `{ok:true}`; scoped by `user_id + endpoint` |

---

## 8. Plugins

The sandbox model and SDK are described in the plugin dev guide; below is the REST surface.

| Method & path | Request | Response / notes |
|---|---|---|
| GET `/api/plugins` | — | `Plugin[]` (my installs, newest first) |
| GET `/api/plugins/active` | — | `Plugin[]` (enabled and not globally disabled) |
| GET `/api/plugins/:id/code` | — | the `text/javascript` source; global_disabled→403 |
| POST `/api/plugins/upload` | byte stream (`application/octet-stream`, ≤1MB), `?lang=ts\|js` | `Plugin` (enabled=false by default); same-name install by me = upgrade overwrite (header `X-Plugin-Updated: true`; when the `permissions` / `allowedHosts` set changes, also `X-Plugin-Perms-Changed: true`, frontend must re-confirm); installs / upgrades are audited (`plugin_install` / `plugin_update`); TS is transpiled server-side by esbuild, syntax errors→400 with the line number |
| POST `/api/plugins/from-url` | `{url}` | `Plugin`; SSRF checks run before the server-side fetch; upgrade semantics as upload (headers and audit included) |
| PATCH `/api/plugins/:id` | `{enabled}` | updated `Plugin` |
| DELETE `/api/plugins/:id` | — | `{ok:true}` |
| GET `/api/server-plugins/pages` | — | `ServerPluginPage[]`; pages registered by server plugins (login required) |
| ANY `/api/ext/:plugin/*path` | defined by plugin manifest | dynamic endpoints of server plugins for signed-in users; only enabled plugins |
| ANY `/api/ext-public/:plugin/*path` | defined by plugin manifest | **no auth**; only routes marked `public:true`, separate 120/min limit |

### 8.1 Server-side AI proxy

| Method & path | Request | Notes |
|---|---|---|
| GET `/api/ai/status` | — | `{enabled, model?}`; whether the AI proxy is configured |
| POST `/api/ai/chat` | `{messages:[{role,content}], temperature?}` | `{content}`; API key stays server-side, 20/min per user; disabled→422 |

### 8.2 End-to-end encryption (E2EE)

E2EE is enabled for all conversations by default (`conversations.e2ee_enabled` defaults to 1; the admin global switch `e2ee.enabled` defaults to on and makes everything plaintext when explicitly `false`). Ciphertext is self-described by the `content` prefix `enc2.` (carrying the keyId; `enc1.` stays supported) — **message field names are unchanged**. The server uses **plan A escrowed conversation keys** (v2 HKDF per-conversation wrapping, master-key ring rotation via `E2EE_MASTER_KEY_PREVIOUS`): members fetch `key` and can send/receive immediately across devices; the server/admin can therefore decrypt (used for admin review). Toggle changes broadcast the `e2ee_state` downlink frame. Threat model and degradation matrix: design doc §13.28–§13.30.

| Method & path | Access | Request / response |
|---|---|---|
| PUT `/api/e2ee/identity` | signed in | `{publicKey, backup}`: base64url X25519 key (exactly 32 bytes), passphrase-encrypted private-key blob (≤8KB) |
| GET `/api/e2ee/identity` | signed in | `{backup, publicKey, registered}` |
| GET `/api/e2ee/identities?userIds=1,2` | signed in | `{identities:{userId:publicKey}}` (≤500 ids) |
| GET `/api/e2ee/conversations/:id/key` | member | `{enabled, key?, keyId?, keys?:[{keyId,key}], found, fromPublicKey?, wrappedKey?}`; when enabled returns the current escrowed key + keyId and all historical versions for decrypting `enc1./enc2.` ciphertext |
| POST `/api/e2ee/conversations/:id/rotate` | group owner/admin; direct member | `{ok:true, keyId}`; rotates the conversation key (old CK archived in `e2ee_conv_secret_versions`), broadcasts `e2ee_state`, audit `e2ee_rotate` |
| PUT `/api/e2ee/conversations/:id/keys` | member | `{fromPublicKey, keys:[{toUserId,wrappedKey}]}`; `fromPublicKey` must match the caller's registered key, targets must be conversation members |
| PUT `/api/e2ee/conversations/:id` | enable=member; disable=owner/admin | `{enabled}`; disabling keeps keys; writes `admin_audits` and broadcasts `e2ee_state` |
| PUT `/api/e2ee/conversations/:id/protected-urls` | member | `{urls:[]}`: `/uploads/` URLs referenced by E2EE conversations join the orphan-GC protected set (≤100) |

Degradation: moderation / chatcard deep validation / media ownership checks are skipped for ciphertext; mentions cleared; conversation lists return `lastMessageType:"encrypted"` with empty preview for encrypted last messages; message search excludes `enc1.%` / `enc2.%`. Clients encrypt with the CK before sending (`AES-256-GCM`, AAD `mc-e2ee|<convId>|<purpose>`, new messages use `enc2.` + base64url(`[2][keyId 4-byte BE][nonce12][ct]`), `enc1.` remains valid), decrypt by keyId on receive, never fall back to plaintext on encryption failure, and report decrypted media URLs via `protected-urls`. All endpoints share the per-UID `e2ee` rate limit (30/min).

### 8.3 Agent runtime & scheduled workflows

| Method & path | Access | Notes |
|---|---|---|
| GET `/api/agents` | signed in | `Agent[]` created by me (with prompt and quota) |
| POST `/api/agents` | signed in | `{name, model?, systemPrompt?, avatarColor?, ratePerMin?, dailyLimit?, maxTokens?}` → `Agent`; name 1–30, unique per owner |
| GET `/api/agents/:id` | owner | `Agent`; non-owner 404 |
| PATCH `/api/agents/:id` | owner | optional fields + `enabled?` → `Agent` |
| DELETE `/api/agents/:id` | owner | `{ok:true}`; soft delete (disabled & unbound from all conversations), history keeps sender snapshots |
| GET `/api/conversations/:id/agents` | conversation member | `AgentBrief[]` (bound and enabled) |
| POST `/api/conversations/:id/agents` | conversation member | `{agentId}` → `{ok:true}`; only your own Agent, broadcasts `conv_change{meta:true}` |
| DELETE `/api/conversations/:id/agents/:agentId` | Agent owner / group owner or admin | `{ok:true}`; unbinding keeps history |
| GET `/api/conversations/:id/agent-runs?limit=20` | conversation member | recent Agent runs (including `status=running` replay entry) |
| GET `/api/conversations/:id/agent-runs/:runId?afterSeq=` | conversation member | `{run, events}`: replay streaming events by `(runId, seq)` |
| GET `/api/agents/:id/audits?limit=` | owner | `{audits: AgentAudit[]}`; hashes only, no prompt/reply text |
| GET `/api/agents/:id/audits/verify` | owner | verify the append-only hash chain → `{ok, count, brokenAt?}` |
| GET `/api/agent-workflows?convId=` | signed in | `AgentWorkflow[]` created by the current user |
| POST `/api/agent-workflows` | signed in | `{name,agentId,convId,prompt,intervalMinutes,enabled?}` → `AgentWorkflow`; interval 5–10080 minutes; must be a conversation member and the Agent owner with a bound Agent |
| PATCH `/api/agent-workflows/:id` | owner | `{name?,prompt?,intervalMinutes?,enabled?}` → `AgentWorkflow` |
| DELETE `/api/agent-workflows/:id` | owner | `{ok:true}` |

- Agent invocation goes only through WS `agent.invoke` / `agent.cancel` / `agent.approve`; there is no REST send endpoint. E2EE conversations reject server-side Agents (the frontend runs the on-device Agent in the browser).
- Tools: `conv_search` (read-only, auto), `conv_send` (write, needs approval), `sandbox_echo` (approved, executed by the standalone `agentd` process), MCP tools `mcp_<server>_<tool>` (always external/write, approval required).

---

## 9. Admin console (`role=admin`, otherwise 403)

### 9.1 Overview & users

| Method & path | Request | Notes |
|---|---|---|
| GET `/api/admin/stats` | — | `{users, conversations, messages, plugins, online, uptimeSeconds, goVersion}` |
| GET `/api/admin/users` | `?page=&pageSize=&kw=&role=&status=` | `{users: AdminUserRow[], total, page, pageSize}` |
| GET `/api/admin/users/:id` | — | `{user, stats:{conversations,messages,plugins}, online}` |
| PUT `/api/admin/users/:id` | `{nickname?, email?}` | `{user}`; admins may edit ordinary users, non-owner cannot edit admin/owner; email must be unique and is marked unverified after change |
| POST `/api/admin/users/:id/kick` | — | `{ok:true, wasOnline}`; disconnects without banning |
| POST `/api/admin/users/:id/ban` | `{days:0-3650, reason?}` | `{ok:true}`; 0 = permanent; tv+1 and pushes `kicked` |
| POST `/api/admin/users/:id/unban` | — | `{ok:true}` |
| POST `/api/admin/users/:id/reset-password` | — | `{newPassword}` (random 12 chars; tv+1 forces re-login) |
| GET `/api/admin/users/:id/call-quota` | — | `{quota}`; user's monthly voice / video call usage and remaining time (`voice` / `video` / `remainingTotalSeconds` / `totalUnlimited`) |
| PUT `/api/admin/users/:id/call-quota` | `{limitMinutes?: >=-1, reset?:bool}` | `{quota}`; `0` = site default, `-1` = unlimited, positive = voice monthly cap; `reset=true` clears usage keeping the limit; audit `set_call_quota` |
| GET `/api/admin/call/stats` | — | `{voice, video}`; users currently in voice / video calls |
| GET `/api/admin/call/connections` | — | `{connections}`; active call connections (`callId/mediaType/group/convId/userId/userName/peerId/peerName/fromUser*/toUser*/protocol/port/candidateType/relayKind/connectedAt`) |
| POST `/api/admin/call/drop` | `{scope:"all"\|"audio"\|"video", message?}` | `{ok:true, voice, video, operator}`; batch drop; affected users get `call.ended{reason:"admin"}` plus a `notice` with the admin message; audit `drop_calls` |
| POST `/api/admin/call/drop-conn` | `{callId, userId, message?}` | `{ok:true, operator}`; drop one connection (direct call ends; group call removes the member); 404 when absent; audit `drop_call_conn` |
| POST `/api/admin/disconnect-all` | `{message?}` | `{ok:true, conns}`; disconnects all connections (WS + voice + video); clients show `disconnected` and auto-reconnect; audit `disconnect_all` |
| POST `/api/admin/users/:id/role` | `{role:"user"\|"admin"}` | `{ok:true, changed}`; owner only; demoting the last admin→403; effective immediately |

### 9.2 Announcements / audits / settings / invites

| Method & path | Request | Notes |
|---|---|---|
| POST `/api/admin/announce` | `{content}` (1-1000 chars) | `{ok:true, convId, messageId, recipients}`; writes the system conversation and pushes over WS to everyone |
| GET `/api/admin/audits` | `?page=&pageSize=` | `{audits, total, page, pageSize}`; operation audit, newest first |
| GET `/api/admin/outbox/failed` | `?limit=20` (max 200) | `MessageOutbox[]` (redacted: `{id,messageId,conversationId,clientMsgId,status,attempts,lastError,createdAt,updatedAt}`, no member snapshots or plugin data) |
| **POST** `/api/admin/outbox/:id/replay` | — | `{ok:true, replayed:true}`; only `failed` rows can be replayed (attempts reset and requeued, audit `outbox_replay`); non-failed returns `{ok:false,replayed:false}` |
| GET `/api/admin/settings` | — | per-domain effective values; **secrets appear only as hasXxx, never echoed**; `site` includes `callEnabled/callForceRelay/callStunServers/callQuotaMinutes/callVideoQuotaMinutes/callVoiceGwUrl/hasCallVoiceGwSecret/callTurnUrl/callTurnUser/hasCallTurnPass/callSfuUrl/e2eeEnabled/mediaDomains` |
| PUT `/api/admin/settings` | `{smtp?, redis?, storage?, site?, chat?, upload?, security?, uploadRelayFallback?}` | `{ok:true, redisNeedsRestart, storageApplied}`; empty secrets = unchanged; SMTP hot-applies, Redis needs a restart; `call*` / `e2eeEnabled` / `mediaDomains` omitted keep stored values; out-of-range values→400; writes an audit |
| POST `/api/admin/settings/smtp/test` | `{to}` | `{ok:true}`; failure→400 with the mail server's original error; writes an audit |
| GET `/api/admin/invites` | — | `InviteCode[]` |
| POST `/api/admin/invites` | `{maxUses:1-1000, expiresDays:0-365, count:1-20}` | `InviteCode[]` |
| POST `/api/admin/invites/:id/disable` | `{disabled}` | `{ok:true}`; disables without deleting |

### 9.3 Storage / backups / online update

| Method & path | Request | Notes |
|---|---|---|
| GET `/api/admin/storage/stats` | — | `{files, bytes, referenced, orphans, orphanBytes}`; local storage only |
| POST `/api/admin/storage/gc` | `{dryRun?}` | `{ok:true, dryRun, deleted, freedBytes}`; cleans orphan attachments |
| GET `/api/admin/settings/storage/providers` | — | list of provider presets (AWS S3 / MinIO / OSS / …) for the admin dropdown |
| POST `/api/admin/settings/storage/test` | current storage config | `{ok:true}`; read-only `HEAD Bucket` check, no object writes; 400 without leaking secrets |
| GET `/api/admin/backups` | — | `{backups: BackupFile[], dir}` |
| POST `/api/admin/backups` | — | `{ok:true, file}`; requires mysqldump |
| GET `/api/admin/update/status` | — | `{available, busy, phase, log, error?, version, commit, channel, repo?, progress, auto}`; `channel` = update channel `stable` / `beta` (prerelease); `auto` = automatic-update state `{enabled, available, channel?, intervalMin, lastCheck?, lastTag?, upToDate, result?, lastError?, nextCheck?, triggeredTag?, skipReason?}`; `log` = current job log window `{start,end,total,more,lines}` |
| GET `/api/admin/update/check?channel=stable\|beta` | — | `{upToDate, local, remote, remoteTag, remoteMsg, remoteNotes?, channel, prerelease?, assets?}` (notes truncated to 8KB; `channel` omitted or invalid falls back to the persisted update channel) |
| POST `/api/admin/update/start` | — | `{started:true}`; systemd deployments only; writes the `web_update` audit |
| GET `/api/admin/update/log?before=&limit=` | — | current job log window `{start,end,total,more,lines}`; last 30 lines by default, `before` cursor pages back, `limit` defaults to 30, max 100 |
| GET `/api/admin/update/jobs?limit=20` | — | `{jobs:[{id,trigger,mode,startedAt,endedAt?,result,fromSha?,toSha?,linesTotal,logFile}]}`; recent jobs, newest first; `limit` defaults to 20, max 50 |
| GET `/api/admin/update/jobs/:id/log?before=&limit=` | — | historical job log window `{start,end,total,more,lines}`; 404 when the job does not exist |
| PUT `/api/admin/update/channel` | `{"channel":"stable"\|"beta"}` | `{channel}`; site owner only, persists the preferred update channel and re-applies the auto-update schedule |
| POST `/api/admin/update/mode` | `{"channel"}` | `{channel}`; compatibility alias for the update channel preference (deprecated) |
| POST `/api/admin/update/auto/enable` | `{"password"}` | `{enabled:true}`; site owner only, requires the current admin login password |
| POST `/api/admin/update/auto/disable` | — | `{enabled:false}`; site owner only, no password needed |
| GET `/api/admin/plugins` | `?page=&pageSize=` | aggregated by name: `{name, version, installCount, enabledCount, globalDisabled, createdAt}` |
| POST `/api/admin/plugins/global-disable` | `{name, disabled}` | `{ok:true, affected}`; effective for every user immediately |
| POST `/api/admin/plugins/purge` | `{name, userId?:0}` | `{ok:true, affected}`; physically deletes install records |

### 9.4 Server plugins (site-wide WASM / JSON manifests)

| Method & path | Request | Notes |
|---|---|---|
| GET `/api/admin/server-plugins` | — | site-wide plugin list, aggregated by name |
| POST `/api/admin/server-plugins` | JSON manifest `{runtime:"json", ...}` | install a JSON-manifest plugin; external URLs require HTTPS + `allowedHosts` + SSRF protection |
| POST `/api/admin/server-plugins/wasm` | byte stream `.wasm` (≤8MB) + manifest | install a WASM plugin (wazero WASI sandbox) |
| PATCH `/api/admin/server-plugins/:id` | `{enabled}` | enable / disable site-wide plugin |
| DELETE `/api/admin/server-plugins/:id` | — | `{ok:true}` |

### 9.5 Group management (read-only; see `旧站迁移方案.md` §8)

| Method & path | Notes |
|---|---|
| GET `/api/admin/groups` | paginated site-wide group list |
| GET `/api/admin/groups/:id` | group details (members / announcement / stats) |
| GET `/api/admin/groups/:id/messages` | group messages (read-only, paginated) |

---

## 10. Public endpoints

| Method & path | Notes |
|---|---|
| GET `/api/health` | `{"status":"ok"}`; liveness probe |
| GET `/api/site` | public site config: `{name, allowRegister, maintenanceMode, maintenanceMessage, requireInviteCode, requireEmail, requireEmailVerify, maxMessageLength, recallMinutes, maxGroupMembers, maxImageMB, maxAudioMB, maxFileMB, maxVideoMB, uploadRelayFallback, call:{enabled,configured}, e2eeEnabled, mediaDomains}`; `call.enabled` only drives UI entry visibility, `call.configured` indicates whether any call server is configured, **no TURN credentials or SFU URL**; `mediaDomains` is the external media domain allowlist (empty = trust none); still available in maintenance mode |
| GET `/api/metrics` | Prometheus text format; requires a Bearer token when `METRICS_TOKEN` is set |

**Calls** (signaling over WS, media via P2P / TURN / SFU): `GET /api/call/config` (auth required, listed under §3) delivers ICE / SFU config, `GET /api/call/quota` and `POST /api/call/usage` handle monthly per-media quotas. One-to-one uplink frames: `call.invite / accept / reject / offer / answer / ice / hangup / usage / switch / video-state / transport / diag`; downlink additionally `call.sfu / switched / peer-state / diag / ended`. Group voice uplink: `call.group.join / leave / offer / answer / cand / relay / invite`; downlink `call.group.state / peer / relay / ended / invite`. Offer/answer/ICE carry **no `toSid`** — the server derives the target from `callId` + sender identity. Calls ending after being answered (≥1s) write a `msgType=call` record message (`{peerId, mediaType, seconds, callerName}`, sender = caller). See backend spec §3.3.1; the server never handles media.

### 10.1 Legacy-site migration (no auth, one-time tickets)

| Method & path | Request | Notes |
|---|---|---|
| POST `/api/migrate/preview` | exported legacy JSON | preview parse result (user / conversation / message counts and conflicts), no writes |
| POST `/api/migrate/start` | `{...}` | start migration, returns a ticket |
| POST `/api/migrate/tick` | `{ticket}` | advance a batch, returns progress |
| POST `/api/migrate/complete` | `{ticket}` | finish and create accounts; mutually exclusive with `complete-existing` |
| POST `/api/migrate/complete-existing` | `{ticket, username, password}` | finish and link to an existing account |

These endpoints have their own rate limit (120/min). See `旧站迁移方案.md` for details.

---

## 11. WebSocket (`/ws`)

### 11.1 Connection & lifecycle

- Handshake: `GET /ws?token=<JWT>` (`?token=` first, falling back to the same-origin `mc_auth` cookie); validates the signature / tv / ban / **Origin allowlist** (`FRONTEND_URL`; non-browser clients without an Origin are allowed); failures close with 401/403/503
- Maintenance mode: non-admin handshakes get 503 `{"error":"站点维护中","maintenance":true}`
- Heartbeat: the client sends `{"type":"ping"}` every 25s → the server answers `{"type":"pong"}` immediately; the server closes after a 60s read timeout
- **Every frame** is re-checked for ban & tv before routing (failures get an `error` frame and disconnect)
- Uplink frame byte cap 64 KB; tv changes / bans / owner password resets push `kicked` then close

### 11.2 Uplink frames (client → server; incl. one-to-one / group call signaling and Agent frames)

| type | payload | notes |
|---|---|---|
| `chat` | `{convId, clientMsgId, content, msgType?, replyToId?, mentions?, forwarded?}` | send a message; 20/min per user; `client_msg_id` has a unique index for idempotency (duplicates replay the original frame); member/ban/length checks; media content must be this site's storage address; for `chatcard`, content is snapshot JSON (≤12000 chars), with sensitive words and media URLs inside the snapshot checked too |
| `typing` | `{convId}` | typing indicator (forwarded to online members) |
| `read` | `{convId, upToId}` | read receipt (clears unread; cursor only moves forward) |
| `recall` | `{messageId}` | recall; sender only, within `recallMinutes` (configurable, 0 = disabled); unread rolls back, broadcasts `recall` |
| `edit` | `{messageId, content}` | edit; sender only, within 5 minutes of creation, un-recalled `text`; length & blocked-word checks like sending |
| `reaction` | `{messageId, emoji, action:"set"\|"remove"}` | one reaction per user per message; broadcasts the delta |
| `delivered` | `{messageId}` | single-chat delivery receipt (forwarded only to the sender) |
| `call.invite` | `{callId, toUserId, mediaType, convId?}` | start a call (online + friend/member check; busy replies `call.busy`) |
| `call.accept` / `call.reject` | `{callId}` | callee answer (idempotent) / reject |
| `call.offer` / `call.answer` | `{callId, sdp}` | SDP exchange; **no toSid**, the server derives the target device from callId |
| `call.ice` | `{callId, candidate}` | trickle ICE (one candidate per frame) |
| `call.hangup` | `{callId}` | hang up; both sides get `call.ended` |
| `call.usage` | `{callId, seconds}` | reported every 15s during a call; de-duplicated at settlement (quota also via `POST /api/call/usage`) |
| `call.switch` | `{callId, mediaType:"audio"\|"video"}` | either side switches voice ↔ video; both quotas checked, elapsed time settled under the old media type; broadcasts `call.switched` |
| `call.video-state` | `{callId, video:boolean}` | camera / screen-share state; peer gets `call.peer-state` (both off >60s auto voice; either on auto video) |
| `call.transport` | `{callId, protocol:"udp"\|"tcp"\|"", port, candidateType, relayKind:"turn"\|"sfu"\|"none"\|""}` | every 3s for the admin connection list (SFU reports tcp/443) |
| `call.diag` | `{callId, phase:"retry"\|"final", attempt, reason, hasRelay?, relayMs?, score?}` | SFU retry progress / final diagnosis (up to 10 retries); forwarded to the peer only, never stored |
| `call.group.join` | `{callId, convId, mediaType:"audio"}` | start or join a group voice call (group conversations only; one call per conversation, max 32; closes after 60s with a single participant) |
| `call.group.leave` | `{callId}` | leave the group call; broadcasts a new member snapshot and settles quota |
| `call.group.offer` / `call.group.answer` | `{callId, toUserId, sdp}` | directed SDP exchange between group-call members |
| `call.group.cand` | `{callId, toUserId, candidate}` | directed ICE candidate between group-call members |
| `call.group.relay` | `{callId}` | ask the whole group to switch to relay and rebuild mesh connections |
| `call.group.invite` | `{callId, toUserId}` | invite a group member (invitee gets a `call.group.invite` prompt) |
| `agent.invoke` | `{convId, agentId, clientMsgId, content}` | trigger an Agent: content is persisted & broadcast as a normal chat first, then a streaming run starts; same `clientMsgId` replays idempotently |
| `agent.cancel` | `{convId, runId}` | cancel a running Agent (caller or group owner/admin); unsaved partial reply is discarded |
| `agent.approve` | `{convId, approvalId, decision:"approve"\|"reject"}` | approve write/external tools (caller or group owner/admin); idempotent; 2-minute timeout means not executed |
| `ping` | — | heartbeat |

### 11.3 Downlink frames (server → client; incl. one-to-one / group call signaling and Agent frames)

| type | payload | when |
|---|---|---|
| `message` | full message body (with the `replyTo` brief and `mentions`, no lookups needed) | new message (fan-out to members; unread recipients also get `conv_change`) |
| `conv_change` | `{convId, lastMessage…, unread…}` | conversation changed (new message / announcement / membership) |
| `typing` | `{convId, userId}` | the counterpart is typing |
| `read` | `{convId, userId, upToId}` | a member read up to a point |
| `recall` | `{messageId, convId, recalledAt}` | recall (server time; clients show the notice for 3 minutes) |
| `message_update` | `{id, convId, content, editedAt}` | edit succeeded |
| `reaction` | `{messageId, convId, emoji, userId, action}` | reaction delta |
| `message_delivered` | `{messageId, convId, userId}` | single-chat delivery |
| `message_admin_deleted` | `{messageId, convId}` | admin deletion |
| `e2ee_state` | `{convId, enabled, byUserId}` | conversation E2EE toggle changed; other clients sync the toggle and clear cached conversation keys |
| `agent_start` | `{convId, runId, agentId, clientMsgId, seq:0, startedAt}` | Agent stream starts |
| `agent_delta` | `{convId, runId, seq, text}` | incremental text (aggregated every 250ms/512B server-side); deduplicate & append by `(runId, seq)` |
| `agent_end` | `{convId, runId, messageId, seq, endedAt}` | success; final reply is also broadcast as a normal `message` frame |
| `agent_tool_call` | `{convId, runId, approvalId?, tool, risk, argsSummary, seq}` | tool call; read-only tools have no `approvalId`, write/external tools carry an approval id |
| `agent_approval` | `{convId, runId, approvalId, status, expiresAt?, seq}` | approval status: `pending` needs human decision, `approved/rejected/timeout/canceled` are terminal |
| `agent_error` | `{convId, runId?, agentId?, clientMsgId?, seq?, messageId?, reason}` | invoke-level failure (no runId) or run-level failure/cancel/timeout |
| `presence` | `{userId, online}` | friend online/offline |
| `user_change` | `{userId, nickname, avatar, avatarColor}` | profile change (update in place, no refresh) |
| `kicked` | `{reason}` | forced sign-out (ban / password reset / logout-others) |
| `call.incoming` | `{callId, fromUserId, fromSid, nickname?, avatar?, mediaType}` | incoming call (60s ring); `fromSid` is display-only |
| `call.accepted` | `{callId, fromSid}` | callee answered (caller sends offer) |
| `call.rejected` / `call.busy` | `{callId}` | rejected / peer busy |
| `call.offer` / `call.answer` | `{callId, sdp}` | peer SDP |
| `call.ice` | `{callId, candidate}` | peer ICE candidate |
| `call.sfu` | `{callId, token}` | short-lived SFU room token (bound to `callId` + user, HMAC signed); issued for SFU video or forced-relay SFU fallback |
| `call.switched` | `{callId, mediaType, by}` | call switched media type (`by` = initiating user id) |
| `call.peer-state` | `{callId, video}` | peer camera / screen-share state (auto voice/video switching) |
| `call.diag` | `{callId, fromUserId, phase, attempt, reason, hasRelay?, relayMs?, score?}` | peer SFU retry / final diagnosis |
| `call.ended` | `{callId, reason?}` | call ended (`hangup` / `timeout` / `disconnect` / `error` / `rejected` / `accepted-elsewhere` / `admin`); admin batch drops also send `notice` |
| `call.group.state` | `{callId, convId, mediaType, members:[{userId,nickname,avatar?}]}` | group-call member snapshot (after join / leave / disconnect) |
| `call.group.peer` | `{callId, convId, fromUserId, peerType:"offer"\|"answer"\|"cand", sdp?, candidate?}` | directed group-call signaling |
| `call.group.relay` | `{callId}` | everyone switches to relay and rebuilds connections |
| `call.group.ended` | `{callId, reason?}` | group call ended (`timeout` / `admin` / `disconnect` etc.) |
| `call.group.invite` | `{callId, convId, convName, inviterId, inviterName, mediaType}` | group-call invitation prompt |
| `notice` | `{level?, message}` | admin message notice (e.g. batch disconnect); `level` ∈ `info` / `warning` |
| `disconnected` | `{message?}` | admin disconnected all connections; clients notify and auto-reconnect without logging out |
| `server_restart` | `{message}` | service restarting; all connections will be dropped |
| `pong` | — | heartbeat reply |
| `error` | `{reason, clientMsgId?}` | business rejection (validation failures etc.; with clientMsgId the client marks the optimistic message failed) |

---

## 12. Error codes

| Status | Meaning | Typical `error` copy |
|---|---|---|
| 400 | validation / business rule | `请输入关键词`, `内容需为 1-N 个字符`, `文件类型不符合` |
| 401 | not signed in / token expired | `登录已过期，请重新登录` (clients redirect to login) |
| 403 | forbidden / banned / maintenance | `账号已被封禁：<原因>`, `没有权限执行此操作` |
| 404 | not found | `会话不存在，无法发送消息` |
| 409 | state conflict | `用户名已被占用`, `对方已是好友或申请中`, `你已在群中`, `邮箱已被绑定` |
| 413 | too large | `插件文件超过 1MB` |
| 422 | business rule disallows | `不能添加自己为好友`, `超过 2 分钟，无法撤回`, `群主不能退群，请先转让` |
| 429 | rate limited | `操作过于频繁，请稍后再试` |
| 500 | internal error | `服务器开小差了，请稍后再试` (the real cause only goes to logs) |
| 503 | dependency unavailable / maintenance | `站点维护中`, `站点要求邮箱验证但邮件服务未配置` |

Rate limiting always returns 429; login failures never reveal whether the account exists (constant copy); 500 causes are logged, never returned.

---

## 13. Entity shapes at a glance

Identical to `web/src/types/proto.ts`; full definitions live there and in `docs/backend/后端需求规格.md` §3.1:

```
User                { id, username, nickname, avatarColor, avatar?, avatarThumb?, email?, role:"user"|"admin", bannedUntil?, banReason? }
User brief          { id, username, nickname, avatarColor, avatarThumb?, avatar? }
Conversation        { id, type:1|2|3, name, avatar?, peer?, ownerId, memberCount, lastMessageId, lastMessageAt,
                      lastMessagePreview, lastMessageType, lastReadMessageId, unreadCount, pinned, muted,
                      archived?, muteAll?, mentionUnread, announcement, announcementAt, announcementBy }
ConversationMember  { userId, role:"owner"|"admin"|"member", mutedUntil?, joinedAt, user:User brief }
Message             { id, conversationId, senderId, senderKind?:"user"|"agent", senderAgentId?,
                      senderAgentName?, senderAgentAvatarColor?, clientMsgId, msgType, content, isRecalled,
                      recalledAt, editedAt, replyToId?, replyTo?, mentions?, forwarded?, reactions?,
                      adminDeletedAt?, createdAt }
FriendItem          { id, friend:User brief, status:0|1|2, createdAt }
Plugin              { id, name, version, description, permissions[], allowedHosts[], enabled, globalDisabled, installedBy, createdAt }
Agent               { id, ownerId, name, avatarColor, model, systemPrompt?, enabled, ratePerMin, dailyLimit, maxTokens, createdAt }
AgentBrief          { id, ownerId, name, avatarColor, enabled }
AgentRun            { id, convId, agentId, userId, triggerMessageId, status:"running"|"done"|"failed"|"canceled"|"timeout", lastSeq, error?, messageId?, startedAt, endedAt? }
AgentRunEvent       { seq, kind:"delta"|"tool_call"|"approval"|"error", text?, payload?, createdAt }
AgentAudit          { id, runId, agentId, conversationId, actorId, action, risk, status, prevHash, hash, inputHash, outputHash, detail, createdAt }
AgentApproval       { id, runId, agentId, conversationId, requesterId, tool, risk, status:"pending"|"approved"|"rejected"|"timeout"|"canceled", decidedBy?, createdAt, decidedAt?, expiresAt? }
AgentWorkflow       { id, ownerId, agentId, convId, name, prompt, intervalMinutes, enabled, nextRunAt, lastRunAt?, lastError?, createdAt }
SearchHit           { messageId, conversationId, convType, convName, senderId, senderNickname, msgType, content, createdAt }
```

> `Conversation.type`: 1 = single chat, 2 = group, 3 = system announcement conversation (not shown in the list).
> `Message.msgType`: built-in `text` / `image` / `audio` / `sticker` / `video` / `chatcard` (merged-forward card snapshot) / `call` (call record, `content` snapshot `{peerId, mediaType, seconds, callerName}`); anything else is a plugin-defined type (≤32 chars, `^[a-z0-9_-]+$`).

> Call server deployment and ports: [Voice / Video Call Server Setup](../ops/语音视频通话服务器配置.md); signaling semantics and quota rules: [Backend Spec §3.3.1](后端需求规格.md).
