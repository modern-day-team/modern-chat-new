# Client Integration Guide

> Applies to: Web (`web/`), the Tauri 2 desktop app (`Modernchat-desktop`), the Kuikly/KMP mobile app (`Modernchat-mobile`), and SSO / Hub components that call the main site's APIs.
> The API contract is defined in `docs/api-spec.md` (API Specification); this document covers **cross-platform conventions and pitfalls only**.

## 1. Server address and origin registration

All clients use the same backend: REST prefix `/api`, WebSocket `/ws`, uploads `/uploads`.

- Clients with a browser engine (Web, Tauri WebView) send an `Origin` header. Each origin must be listed in the server's `FRONTEND_URL` (comma-separated), otherwise **the WS handshake is rejected and cross-origin REST calls are blocked by the browser**. Typical values:
  - Web dev `http://localhost:5173`; production `https://chat.example.com`
  - Tauri dev `http://localhost:1420` (the `devUrl` in `tauri.conf.json`)
  - Tauri production `tauri://localhost` / `https://tauri.localhost` (Windows uses the latter)
  - Kuikly H5 debug ports as applicable
- Native clients without an `Origin` (Android Kuikly/KMP network stack, Go programs) are not subject to the origin whitelist, but still need a valid JWT.
- `FRONTEND_URL` is also used as the password-reset link prefix — don't list only one address and break links for other platforms.

## 2. Login and tokens

- Password login: `POST /api/auth/login {username,password}` → `{token,user}`; with 2FA enabled it first returns `{twofa:true,ticket,method}`, then `POST /api/auth/2fa/verify {ticket,code}` for the token (5 verification attempts per ticket; `POST /api/auth/2fa/email-code {ticket}` sends the login email code without consuming that budget).
- Desktop apps should use QR login: `POST /api/auth/qr/start` → `{token, expiresAt, bind}`, render the QR → poll `POST /api/auth/qr/status {token, bind?}` every 2.5s → receive the token on `confirmed`. The mobile side calls `POST /api/auth/qr/confirm`. Tickets are single-use (the first successful poll consumes it; retries get nothing); poll with a POST body so the token never enters access logs. **When the account has 2FA enabled, `confirmed` carries `twofa:true,ticket,method` instead of a token** — call `POST /api/auth/2fa/verify {ticket,code}` to obtain the session.
  - **QR payload format**: `https://<site>/app/qr/<ticket>` (the ticket is `start`'s `token`, 256-bit random). Desktop can set `VITE_QR_BASE` to the site front-end address (defaults to the API base); **mobile only needs the last URL path segment as the ticket** — it does not need to open that URL.
  - **Initiator binding (`bind`)**: `start` also sets the `mc_qr_bind` HttpOnly cookie (path `/api/auth/qr`, `SameSite=Lax`) for browser clients and returns `bind` in the body. `status` accepts either the matching cookie or a matching body `bind`; when neither matches, a confirmed ticket is invalidated and returns `expired`. **Tauri desktop and native clients, which cannot rely on cross-site cookies, must echo `bind` in every `status` body** (keep it in memory; never in URLs or logs).
  - **State machine**: `pending` / `confirmed` (with `token` + `user`, or `twofa:true,ticket,method`) / `expired` (5 minutes, already consumed, or bind mismatch); on `expired` the desktop should call `start` again. `confirm` requires a valid mobile JWT; an invalid ticket returns 400.
  - **Implemented**: `Modernchat-desktop` `src/hooks/useQrLogin.ts` / `src/components/QrLogin.tsx` (generate + poll + `bind` echo + 2FA second factor); `Modernchat-mobile` `shared/src/commonMain/kotlin/com/modernchat/mobile/pages/QrLoginPage.kt` (Me → Scan to confirm: camera scan or paste the QR link/ticket, calling `confirm` only — never poll `status` from the phone).
  - **E2EE compatibility**: the core enables E2EE by default for all conversations (`enc1.`/`enc2.` envelope). Clients should fetch the escrowed conversation key via `GET /api/e2ee/conversations/:id/key` (`key`/`keyId` plus historical `keys:[{keyId,key}]`, all base64url 32 bytes; after a conversation/global disable the server still returns existing keys read-only for history decryption). `enc1.` tries current/historical CKs; `enc2.` is `enc2.` + base64url(`[ver=2][keyId 4-byte BE][nonce12][ciphertext+tag]`) and selects the key by keyId; AAD is `mc-e2ee|<convId>|<purpose>`. New messages use the current `keyId` with `enc2.` (or compatible `enc1.`), encrypt/decrypt with `AES-256-GCM`; never fall back to plaintext when encryption fails. Only text/chatcard bodies are encrypted; images, voice, video and files are sent as plaintext URLs and are not end-to-end encrypted. Non-E2EE clients must show a placeholder instead of rendering ciphertext as text or media URLs.
    - **Key rotation**: after `POST /api/e2ee/conversations/:id/rotate` the server broadcasts `e2ee_state`; clients must clear the conversation key cache and refetch the `keys` list; historical `enc1./enc2.` messages decrypt with the matching keyId or historical CK fallback.
    - **Decrypt retry & pending state (core #181–#184, 2026-12-19; optimized 2026-12-20)**: key fetch / account unlock can finish milliseconds after a message arrives. Clients must not flash "cannot decrypt" on the first failure — show a `Decrypting…` placeholder first and retry **key-fetch failures** with short backoff (core's `DECRYPT_RETRY_DELAYS=[100,250,450,650]`, at most 5 attempts). Once the key is available, a GCM decrypt failure (corrupt ciphertext / key mismatch) is deterministic and falls back to the "undecryptable encrypted message" placeholder immediately without waiting. Edit frames follow the same rule.
- SSO flow: `GET /api/auth/sso/start?redirect=` → hub → `callback` → `POST /api/auth/sso/exchange {ticket}`; if the account has 2FA enabled, exchange returns `{twofa:true,ticket,method}` and the client must call `POST /api/auth/2fa/verify {ticket,code}` before receiving a token.
- **Hub is the OAuth Provider (landed 2026-11-23)**: the group's unified sign-in centre is `Modernchat-Hub`, not the SSO service itself. This site is an OAuth client with **zero code changes** — configure:
  - `SSO_HUB_URL` = Hub public base URL (e.g. `https://hub.example.com`)
  - `SSO_CLIENT_ID` / `SSO_CLIENT_SECRET` = credentials registered by an admin on Hub's dashboard (secret shown once)
  - `SSO_SITE_URL` = this site's public URL; `SSO_APP_BASE` defaults to `/app`
  - SSO is enabled only when all four `SSO_*` values plus `JWT_SECRET` are set; otherwise `GET /api/auth/sso/status` returns `enabled:false` and the login page hides SSO
  - Hub endpoints: `GET /oauth/authorize` (requires Hub login), `POST /api/oauth/token` (JSON body, **no `grant_type`**), `GET /api/oauth/userinfo`; redirect_uri is exact-matched; codes are one-time/5 min, tokens 24 h. This site links or creates accounts by `username` + `email`.
- Token storage:
  - **Always call REST with `Authorization: Bearer <token>`.** REST only accepts Bearer (not cookies, to avoid CSRF); the `mc_auth` cookie is only for browser media loading (`/uploads`) and WS fallback.
  - Web: `localStorage` (key `mc_token`). Desktop/mobile: platform secure storage (Tauri OS keychain, Android platform secure storage). **Never write tokens to logs, crash reports, or URLs.**
  - JWT lasts 7 days. Password change / reset / ban / `logout-others` invalidate `token_version`; on 401 clear the local token and go to login.
- Logout: `POST /api/auth/logout` only clears the cookie and does not revoke the JWT. Use `POST /api/me/logout-others` for global sign-out, or `DELETE /api/me/sessions/:id` to sign out one device.

## 3. Client identity and sessions

- Authenticated requests may send these headers (optional, ≤32 chars, invalid values ignored):
  - `X-Client-Platform`: `web` | `desktop` | `mobile` | `tablet` | `other`
  - `X-Client-Type`: subtype such as `tauri` / `kuikly-android` / `kuikly-h5` / `browser`
  - `X-Client-Version`: app version, e.g. `0.1.0`
- Every JWT contains a 128-bit session ID (`sid`). The server records it on first request using the headers above, then only refreshes `lastSeenAt`. `GET /api/me/sessions` lists sessions; `DELETE /api/me/sessions/:id` revokes one (the token is rejected immediately and its WS is disconnected).
- WS handshakes also accept `?platform=&clientType=&appVersion=` for flows like QR login where the token arrives before the client identity.
- Show a session list in settings (L3, low-frequency, owner-only): platform, version, IP, last seen, and a "sign out this device" action.

## 4. WebSocket realtime channel

- Connect to `GET /ws?token=<JWT>`; cookie fallback is for browsers only. Browser origins must be in `FRONTEND_URL`.
- Send `{"type":"ping"}` every 25s; server replies `pong` (read timeout 60s).
- Frame shapes are defined by `ClientFrame` / `ServerFrame` in `web/src/types/proto.ts` — **the single source of truth**; align your types field by field, don't guess.
- Idempotency: always include `clientMsgId` (UUID) with text messages; after reconnect use `/api/conversations/:id/messages?afterId=` for incremental catch-up.
- Read-cursor backfill: live `read` frames are only broadcast when `MarkRead` takes effect, so frames missed while offline cannot be replayed. After entering a conversation or reconnecting, call `GET /api/conversations/:id/read-cursors` (returns `{cursors:{"<userId>": lastReadMessageId}}`) and merge the historical cursors; live state still comes from `read` frames.
- Calls: one-to-one and group-call signaling frames (`call.*` / `call.group.*`), config and quota endpoints (`GET /api/call/config`, `GET /api/call/quota`, `POST /api/call/usage`), and call record messages (`msgType=call`, `content` snapshot `{peerId, mediaType, seconds, callerName}`) follow `proto.ts` and backend spec §3.3.1. TURN credentials and SFU tokens are only delivered by authenticated responses.
- A `kicked` frame means forced sign-out (ban / password reset / session revoked): clear the token and return to login.
- Keep stale data during background refresh; apply WS events locally first, prefer targeted updates over full refetches.

## 5. Version negotiation

`GET /api/client/version?platform=&clientType=&appVersion=` (public) returns `{version,minVersion,upgradeRequired,message?}`. Call it at startup; when `upgradeRequired=true`, prompt the user to upgrade (never hard-block, to avoid mass lockout during offline releases). `minVersion` comes from `MIN_CLIENT_VERSION`; when unset it is always false.

## 6. Uploads and attachments

- Upload via `POST /api/upload?kind=image|audio|video|file|sticker`, multipart field `file`; do not set `Content-Type` (let the runtime add the boundary).
- Reading `/uploads/...` requires login: browsers rely on the same-origin HttpOnly cookie for `<img>/<video>`; native clients use Bearer. **Never lazy-load message images** (virtual list measurement depends on real height).
- The server detects real file types from headers; compress on the client to save bandwidth (Web images: max edge 1600 / webp).

## 7. Multi-client consistency checklist

1. REST shapes match `docs/api-spec.md` §3.2; errors are always `{"error":"Chinese message"}`; 401 always clears the token.
2. WS frames match `proto.ts` field by field; `clientMsgId` is idempotent; reconnect uses incremental catch-up; read state is backfilled via `read-cursors`.
3. i18n keys are added to both Chinese and English; server Chinese errors are mapped via `errors.ts`.
4. UI entry points follow the three-layer information architecture (L1 main / L2 detail panel / L3 settings); classify before adding a new entry.
5. After a release, smoke-test: login → conversation list → send message → refresh → reconnect → attachment load; clients with calls also verify start / answer / hang-up and quota prompts.
