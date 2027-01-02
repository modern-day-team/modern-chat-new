# Changelog

This file records the important changes of ModernChat. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), versioning follows [Semantic Versioning](https://semver.org/).

Released versions keep only a summary (categories + headline items) and an archive link; full per-version records live in [docs/changelog/README.md](docs/changelog/README.md) (Chinese) and `docs/changelog/en/` (English). `[Unreleased]` keeps the full entries and is archived on release.

> The project is currently in the `0.x` stage; in `0.MINOR.PATCH`, an increment of MINOR indicates potentially incompatible changes.

---

## [Unreleased]

> **Release highlights** (includes the call-series work completed earlier by Kimi Code in PRs #271–#291 plus the following 11 fix rounds, PRs #292–#302)
> - **Call experience**: new admin "Call management" tab (live connections + per-row / batch disconnect); voice and video quotas tracked separately with "Unlimited" shown for admins/owner; draggable/resizable call window with separate-window mode, screen sharing and voice↔video switching; three video quality tiers (360P by default / 720P / 1080P for admins) with automatic adaptation; call records and route display, records now store the caller's name (`callerName`) and can be clicked to call again.
> - **Relay and success rate**: video calls through SFU (per-call room tokens); with forced relay on, voice calls also go through SFU server relay; silent retries for the config endpoint plus a server-side TURN credential cache; SFU transport fixed for RTCP / NACK / keyframe requests, with up to 10 automatic retries and a fault-attribution notice only after all of them fail.
> - **Stability and security**: fixed black remote video, choppy/laggy video, double audio in SFU mode, false "no answer" at 60 s, the off-screen hang-up button on phones, and the voice-gateway concurrency block / occasional issuance timeouts; fixed E2EE messages stuck on "Decrypting…" and quotes showing ciphertext or "cannot be decrypted on this device"; escrow key v2 wrapping with master-key rotation; plugin hardening and web kernel layering refactors.
> - **Account and UI**: fixed logout on refresh and "failed to load conversations" on multi-tab / multi-device (401 only acts on the current token, with retries); overlay stacking, tooltip placement, brand icons, mobile layout and an overall UI polish pass.

### Added

**Video call quality tiers with adaptive switching** — 360P by default, switchable to 720P, 1080P for admins/owner, and automatic up/down switching based on the network
- **Three tiers**: 360P (640×360@24fps, 800 kbps cap, default), 720P (1280×720@30fps, 1.5 Mbps, the highest a regular user can pick) and 1080P (1920×1080@30fps, 3 Mbps, admins/owner only). A tier drives both the capture constraints (`getUserMedia` / `track.applyConstraints` for resolution and frame rate) and the video sender bitrate cap (`RTCRtpSender.setParameters` with `maintain-framerate`), for both P2P and SFU (server relay) video calls; switching tiers needs no SDP renegotiation
- **Auto quality (default)**: starts at 360P and samples available outgoing bitrate, RTT, packet loss and `qualityLimitationReason` from `RTCPeerConnection.getStats()` every 4 s; it upgrades one tier only after two consecutive healthy samples (360P → 720P, or up to 1080P for admins) and immediately drops one tier when bandwidth-limited / loss ≥10% / RTT too high, then cools down for 20 s to avoid flapping; browsers without `availableOutgoingBitrate` fall back to `downlink` from the Network Information API. Changes show "Good network — video quality upgraded to 720P" / "Network degraded — video quality lowered to 360P"
- **In-call switcher**: the video call control bar gains a quality button showing the current "Auto 360P" / "720P" etc.; the menu offers Auto / 360P / 720P (plus 1080P for admins/owner) and the choice is persisted locally; voice calls do not show it
- **Note**: 1080P is reserved for admins/owner (checked from the role and owner flag of `/api/me`; a non-admin with 1080P stored locally falls back to 720P)

**Admin "Call management" tab** — when voice/video calls are configured, a new admin tab lists live call connections (who → whom, voice or video, protocol and port, TURN/SFU relay or direct) with bulk and per-connection disconnect
- **Connection reporting**: while in a call the client reads the selected candidate pair from `RTCPeerConnection.getStats()` every 3 s and reports protocol (UDP/TCP), port, candidate type and relay kind (TURN / SFU / direct / LAN) via the `call.transport` frame (SFU mode reports wss tcp/443); the server stores it per participant (1:1 both sides, group call per member)
- **Admin APIs**: `GET /api/admin/call/connections` lists all connections; `POST /api/admin/call/drop-conn` disconnects a single one (1:1 ends the call, group removes that member and settles quota); affected users get `call.ended` (reason=admin) and a `notice` with the admin message
- **Bulk actions moved**: "Disconnect all voice/video calls", "Disconnect voice calls" and "Disconnect video calls" moved from user management into the call management tab (still with a message dialog); user management keeps "Disconnect all connections" (WS + calls)
- **Settings fix**: admin site settings now use a dedicated `AdminSettingsSite` type (`mediaDomains` is a newline-separated string), fixing `mediaDomains.join is not a function` when loading system settings

**Call server docs, media domain whitelist, call window and voice/video switching** — added a call server setup guide and an admin port warning; `/api/site` now exposes a media domain whitelist; the call window is draggable/resizable, supports a separate window and screen sharing; voice and video calls can switch between each other
- **Docs & notice**: new `docs/ops/语音视频通话服务器配置.md` (TURN/SFU deployment, ports to open, troubleshooting; mirrored to `call-servers.md` on the website); the admin "Voice / Video call configuration" section shows "Please open the required ports on the voice/video call servers…" with a "View the docs" link
- **Media domain whitelist**: new site setting `site.mediaDomains` (newline/comma separated, `*.example.com` supported) returned by `/api/site` as `mediaDomains`; editable in admin site settings; empty means no external domain is trusted
- **Admin call management**: `/api/admin/call/stats` returns current voice/video call participant counts shown above the user table; new "Disconnect all connections", "Disconnect all voice/video calls", "Disconnect voice calls" and "Disconnect video calls" buttons (dialog asks for a reason; users get a notice including the admin message); disconnecting all connections sends a `disconnected` frame and reconnects automatically
- **Call window**: new settings preference "Call window" (on page / separate window, applied to the next call; separate window uses Document Picture-in-Picture with fallback); floating window can be dragged (top bar) and resized from all four corners, min 340×150 (voice) / 350×280 (video), clamped to the viewport and persisted
- **Screen sharing**: video calls get a "Share screen" button (`getDisplayMedia`), swapping the video track via `replaceTrack` and restoring the camera on stop
- **Voice ↔ video switching**: new `call.switch` / `call.switched` frames; either side can switch (quota checks for both, usage settled under the old media type, fresh SFU token for video, fresh TURN credentials for voice); both sides with camera/screen share off for 60 seconds auto-switch to voice, either side turning camera/screen share on auto-switches to video, with notices and a final "Switched! Route: {line}" toast

**Voice/video call time quotas and group voice call enhancements** — voice and video call minutes are limited separately (0 = unlimited); group voice calls now auto-close after 60 seconds with a single participant and support inviting members
- **Quota model**: `call_quota` gains `video_used_seconds` (migration `0052_call_quota_video`); voice usage goes to `used_seconds`, video usage to `video_used_seconds`; direct calls, group calls and periodic front-end reports all accumulate by media type
- **Site settings**: `site.callVideoQuotaMinutes` defaults to 60; `site.callQuotaMinutes` now treats 0 as unlimited (default 300); admin gets a standalone "Voice / Video call configuration" section below object storage
- **Quota API**: `/api/call/quota` adds `voice` / `video` dimensions (used seconds, remaining seconds, unlimited flag); `/api/call/usage` lets the client report seconds during a call (deducted from the WS hangup settlement to avoid double counting); admin `/api/admin/users/:id/call-quota` returns voice/video used, remaining and combined remaining
- **Notices**: voice keeps the 30/10 minute reminders; video warns at 30 minutes ("You have 30 minutes of video call time left"), shows a persistent countdown below 10 minutes with a 15-second live reminder, and ends when exhausted
- **Settings page**: new "Time remaining" section showing voice/video remaining and used time from the server (unlimited shown as "Unlimited")
- **User management**: each user row gets a "View voice/video call time" button and dialog showing the user name, total remaining, voice remaining, video remaining and used time
- **Group voice call**: a call with only one participant auto-closes after 60 seconds (`call.group.ended` reason=timeout); the chat header shows "Voice call in progress — {n}"; the floating panel adds an "Invite members" button and invitees get a "From {inviter} in {conv}: you are invited to a group voice call" prompt to join or dismiss

**Video calls via SFU (optional)** — when the site owner configures a `wss://` SFU URL, video calls are relayed through the SFU; voice calls keep using P2P / TURN by default (and also switch to SFU when forced relay is on, see the fixes below)
- **Configuration**: new site setting `site.callSfuUrl` (env `SFU_URL` as fallback); the admin "video call SFU URL" field takes `wss://video.example.com/websocket`, and leaving it empty keeps video on P2P
- **API and validation**: `/api/call/config` now returns `sfuUrl` (address only, no credentials); saving validates that it is an absolute `ws://` or `wss://` URL
- **Front end**: new `web/src/components/call/sfu.ts` connects the SFU WebSocket, answers the SFU-offered SDP and exchanges ICE candidates; `CallOverlay` uses SFU when the call is video and an SFU URL is configured (SDP no longer exchanged peer-to-peer), showing "Failed to connect the video relay server" on failure; the route label shows "Server relay"

**Call record messages and connection route display** — a finished voice/video call leaves a call record in the conversation, and the current connection route is shown during the call
- **Call record**: when a call ends (answered for at least 1 second), the server writes a `msgType=call` message into the conversation. Its content is a JSON snapshot (`peerId/mediaType/seconds/callerName`, where `callerName` is the caller's display name; the original `callerId` was replaced later, see the fixes below), with the sender set to the caller — the record belongs to the caller's side and is visible to both parties
- **Call again**: the record card shows direction (outgoing/incoming), peer nickname and duration; only the caller's side can click it (redials with the original media type). Ownership is determined by the message `senderId` (the caller)
- **Route display**: during a call, the selected candidate pair from `RTCPeerConnection.getStats()` is read every 3 seconds and the route is derived from both sides' `candidateType` and shown in the floating panel's status bar: host+host is "LAN direct", either side relay is "Server relay", otherwise "P2P"; group mesh calls aggregate all connections and show the worst one
- **Compatibility**: conversation list previews, search hits, system notifications and the plugin render pipeline all handle `msgType=call` instead of falling back to "unknown message type"

### Security

**E2EE escrow key wrapping upgraded and rotation hardened** — escrowed conversation keys moved from direct AES-GCM under the master key to v2 wrapping with per-conversation derived KEKs, and master-key rotation is now supported without downtime
- **v2 wrapping + per-conversation HKDF**: new sealed values use `v2:base64url(nonce12 || AES-256-GCM(KEK, ck))` with `KEK = HKDF-SHA256(master key, salt=convId 4 bytes big-endian, info="mc-escrow-ck-v2")` and AAD `mc-escrow-ck-v2|<convId>`, so each conversation gets an independent key-encryption key. Prefixless legacy values still decrypt and are lazily re-sealed as v2 on read
- **Master key ring**: added `E2EE_MASTER_KEY_PREVIOUS` (comma/semicolon/whitespace separated, multiple keys allowed); during rotation old seals are opened with a previous key and re-sealed under the new primary key automatically, with no offline batch migration. Invalid master-key configuration now fails on first key access instead of being silently ignored
- **Fixed lost-key bug on historical version residue**: when re-enabling a conversation with no encrypted history, `SetEnabledWithRotate` used to delete only `e2ee_conv_secrets` and leave `e2ee_conv_secret_versions` behind, so a new key restarting at keyId=1 collided with a stale historical row on later rotation and was silently swallowed by `ON CONFLICT DO NOTHING`, permanently losing the old key. Both tables are now cleared in the same transaction; rotation assigns `max(current, historical keyId) + 1`, the conditional update checks `wrapped_key` too, and legacy occupied version numbers are archived under a fresh free id
- **Exact ciphertext prefix check**: `HasEncryptedMessages` changed from `LIKE 'enc%'` to matching only `enc1.%` / `enc2.%`, so plaintext starting with "enc" is no longer misdetected as encrypted history
- **Tests**: added unit tests for v2 wrap round-trip / conversation binding, legacy compatibility, master-key ring rotation and rewrap flag, and invalid configuration; `go test ./...` all green

**Plugin pipeline hardening and resource bounds** — closed resource-limit gaps and a same-origin XSS surface in both plugin hosts, and fixed orphan KV cleanup on admin force-purge
- **Fixed `api.message.edit` always failing**: `usePluginHost` called the async `editMessage()` without `await`, so `postMessage` threw `DataCloneError` while cloning a Promise and the plugin always saw a failure; it now awaits the result and returns a boolean
- **User plugin resource bounds**: `api.storage` keys are 1-120 characters, max 500 keys per plugin, and both key and value count toward the 256 KB quota (closing the huge-empty-key quota bypass); `api.request` now has a 15-second timeout, a method whitelist and a 1 MB request body cap, with all response bodies capped at 2 MB; `registerMessageRenderer` validates the message type and allows at most 50 renderers; `theme.apply` accepts at most 64 variables; each plugin is limited to 32 concurrent host calls and 128 pending sandbox RPCs
- **Same-origin XSS hardening for server plugin responses**: `/api/ext/*` and `/api/ext-public/*` only emit `application/json` or `text/plain` with `X-Content-Type-Options: nosniff`, so upstream or WASM responses declaring `text/html` / `image/svg+xml` are no longer executed as same-origin documents; plugin code downloads also send `nosniff` and `no-store`
- **WASM non-JSON request bodies**: non-JSON bodies are encoded as a JSON string in the stdin envelope's `body` instead of failing the whole request with 502
- **Admin force-purge orphan KV cleanup**: `PurgeByName` now deletes matching `plugin_user_data` rows in the same transaction; deleting a server plugin also clears its `auth.qr` / `db.query` rate-limiter state
- **Server plugin manifest validation**: duplicate `pages.id`, `routes(method+path)` and `jobs.name` declarations are rejected
- **Tests**: added unit tests for dynamic response Content-Type sanitization, duplicate manifest declarations and the sandbox RPC limit

### Fixed

**Desktop client read cursors: new `GET /api/conversations/:id/read-cursors`**
- **Endpoint**: returns every member's current read cursor `{"cursors": {"<userId>": <lastReadMessageId>}}` (reads `user_conversations.last_read_message_id`; members without an inbox row are omitted); requires login and conversation membership (404 when the conversation does not exist, 403 for non-members, 400 for an invalid conversation id)
- **Why**: live `read` frames are only broadcast when `MarkRead` actually changes something, so read frames missed while a desktop client restarts or is offline cannot be recovered and history stays on "sent"; the client calls this endpoint when entering a conversation to merge historical cursors and restore "read / sent" state, while live updates still come from `read` frames
- **Implementation**: `ConversationStore.ReadCursors` + `ConversationHandler.ReadCursors`, route registered in the authenticated conversation group; store and handler unit tests added (member 200, non-member 403 without querying cursors, missing conversation 404, invalid id 400); API reference and backend requirements spec updated

**No more hard-coded site / call-server addresses in source: all injected via environment variables**
- **Email-template site URL moved to an environment variable**: the `https://<main-site-domain>` / `https://<account-center-domain>` prefixes in the 7 HTML templates under `docs/backend/email-templates/` are replaced with the `{{siteUrl}}` placeholder; `RenderMailTemplate` injects it automatically — from the `SITE_URL` environment variable, falling back to the first `FRONTEND_URL` origin when unset (unit test added); `scripts/install.sh` and `docker-compose.yml` now write `SITE_URL`, and the ops manual documents it; the template docs explain that changing domains only needs an env change
- **Real addresses removed from source comments and test fixtures**: the real voice-gateway IP and SFU domain used as examples in config comments and URL-validation tests are replaced with `example.com` and the documentation range `203.0.113.10`; the main-site source no longer contains real server addresses (domains remain only in historical changelogs and migration docs)

**Smoother video in both directions: no more periodic forced keyframes from the SFU, motion-tuned camera track and a higher 360P bitrate cap**
- **No more forced keyframe every 3 seconds**: `sfu-ws` used to send a PLI keyframe request to every connection in the room every 3 seconds, forcing the encoder to produce a large keyframe on a timer — a bitrate spike and periodic stutter on rate-limited links (the "my own preview is smooth but the other side sees me stutter" symptom). Now a keyframe is requested once when a new subscriber gets the track, and afterwards purely on demand: PLI/FIR from the subscriber's decoder (packet loss / startup) is forwarded to the publisher in real time via `drainSenderRTCP → requestKeyFrame` (coalesced to 500 ms to avoid PLI storms), leaving the encoder alone the rest of the time
- **Camera track `contentHint = 'motion'`**: captured camera video tracks are marked motion-first so that on weak links / under a bitrate cap the encoder protects frame rate and motion smoothness instead of spending bits on static detail (screen-share tracks are left untouched to favour clarity)
- **360P send bitrate cap 500 kbps → 800 kbps**: at the default tier (auto baseline) 500 kbps was not enough when people move — the encoder had to drop frames or smear the picture; 800 kbps keeps the default tier responsive (720P / 1080P remain 1.5 / 3 Mbps; the auto upgrade "saturated" heuristic follows the new cap and the unit tests were updated)

**Video call local preview stuck on a single frame (your own small window does not move)** — the remote side still receives live video, but your own preview only shows a still image
- **Cause**: the local preview `<video>` bound `srcObject` and called `play()` the instant the floating window was conditionally rendered + teleported; at that moment the element might not be attached to the document yet, so `play()` was rejected without a retry and the element stayed on its first frame. Camera capture and SFU sending were unaffected, so the peer saw live video (both sides behaved the same)
- **Fix**: added local-preview "playback self-healing" `ensureLocalPreviewPlaying()` — always enforces `muted` / `playsInline`, re-binds `srcObject` when needed (without overriding the preview while screen sharing) and calls `play()` again whenever the element is `paused`; it runs after element mount (`nextTick`), on connect (`enterActive`), from the per-second call timer, on `visibilitychange` back to visible, when a quality change rebuilds the camera track, and when screen sharing stops; tapping the local thumbnail also resumes playback with that user gesture as a fallback when the autoplay policy blocks it

**More reliable forced-relay connections with fewer popups: silent retries, SFU fallback and TURN credential caching**; the admin "View the docs" link now points to GitHub
- **Fewer popups, higher success rate**: when `/api/call/config` fails or reports forced relay unavailable (no TURN), the client no longer shows an error/cancels immediately — it **retries silently** (up to 4 attempts, 5 s budget, no prompts while retrying); if TURN is still unavailable but SFU is configured it **falls back to server relay via SFU** (video already uses SFU; voice switches to SFU too — still server relay, not P2P) and connects without any notice; only when neither TURN nor SFU is available (or the config endpoint is unreachable) does it show the final "Connection failed. Reason: … the problem is on your side…" notice card and end the call; SFU retry progress is now shown in the call status line instead of a toast per attempt, and the final attribution notice only appears after all 10 attempts fail
- **Server-side TURN credential cache**: `/api/call/config` remembers each user's most recent gateway-issued TURN credential (validated against the gateway URL, refreshed 5 minutes before expiry), so brief gateway hiccups reuse a valid credential — raising forced-relay success and avoiding a gateway round-trip on every call
- **Voice calls can fall back to SFU server relay**: the server now also issues SFU room tokens for audio calls (on accept and on every media switch), and the client uses SFU to carry audio when forced relay is unavailable (remote audio bound to the hidden `<audio>`), reusing the existing 10-attempt SFU retry and fault-attribution flow
- **API hygiene**: `/api/call/config` no longer returns `forceRelayDetail` (which contained internal gateway URLs / gateway response bodies); the raw error is only logged server-side at WARN; `voicegw.Reason` now classifies `context.Canceled` as a generic failure instead of "gateway timeout", with unit tests
- **Admin settings "View the docs"**: the link now points to the corresponding GitHub document `docs/ops/语音视频通话服务器配置.md` instead of the website mirror

**Forced relay failures now show the concrete reason and end the call (no more P2P fallback)**, plus a fix for occasional voice-gateway issuance timeouts
- **No direct/P2P fallback**: when the site admin enables "force all traffic through relay" but no TURN credential can be obtained, the call previously showed a notice and silently downgraded to direct/P2P; now direct-call start/accept, switching back to audio mid-call and group voice start/join no longer silently fall back to direct on `forceRelayUnavailable` (the cached ICE config is cleared so a later call cannot skip the check). **This was refined by the follow-up change: retry silently first, route voice through SFU server relay when SFU is available, and only cancel the call with the reason-based final notice card when relay truly cannot be established (see the entry above)**
- **Concrete reasons**: `GET /api/call/config` now returns `forceRelayReason` when forced relay is unavailable (the raw error is only logged server-side at WARN; `forceRelayDetail` is no longer echoed to clients): `turn_not_configured`, `voicegw_config_incomplete`, `voicegw_unreachable`, `voicegw_timeout`, `voicegw_rejected` (gateway 4xx — wrong secret/signature), `voicegw_server_error`, `voicegw_bad_response`, `voicegw_failed`, `turn_config_incomplete`; the web client translates the code into "Cannot set up the server relay: {reason}. This call has been cancelled" (zh + en copy)
- **Voice-gateway client robustness**: `voicegw.Client` now opens a fresh short-lived connection per issuance and disables HTTP/2 (production saw reused idle connections silently dropped, so requests hung until the 4 s budget expired while the gateway log had no record, triggering `forceRelayUnavailable`); added `voicegw.Reason(err)` to classify failures into the codes above with unit tests (timeout / 4xx / 5xx / non-JSON / unreachable / other)
- **Tests & docs**: unit test for the reason-code → copy-key mapping; `docs/backend/API文档.md` and the website `api-reference` document the new `/api/call/config` fields and values

**Incoming call records could display your own name when `callerName` was missing** — the fallback looked up the wrong user
- **Web** (`MessageRow.vue` / `messageRules.ts`): for an incoming record the counterpart is the caller (the message `senderId`), but when `callerName` was empty it fell back to looking up `peerId` by member name — and in an incoming record `peerId` is the receiver (yourself), so group chats showed your own name as the counterpart. Added `callRecordCounterpartId()`: outgoing uses `peerId`, incoming uses the message `senderId` (returns `null` when absent, in which case the template shows only the title); the incoming name prefers `callerName` and otherwise resolves the member name by the caller id, and the "· name" suffix is now omitted when the name is empty. Unit tests added

**Call records now store the caller's name (`callerName`)** — voice and video call records no longer store the caller's user id (`callerId`)
- **Server** (`server/internal/ws/call_record.go`): the call-record JSON snapshot drops `callerId` (caller uid) in favour of `callerName` (caller display name — nickname first, username as fallback) for both voice and video calls; the name is resolved via `UserStore.ByIDBasic` (empty when the user cannot be found). Unit tests updated, including an assertion that the payload no longer contains `callerId`
- **Web**: `parseCallRecord()` reads `callerName` (legacy records that only carry `callerId` still parse, with an empty `callerName`, so no record is dropped); which side the record belongs to is now derived from the message `senderId` (the server has always written the caller there), with `isOutgoingCallRecord()` updated accordingly; incoming records can fall back to `callerName` for the peer name. No migration needed — existing records keep rendering

**Choppy/laggy video calls, invisible hang-up button on phones, logout on refresh and AI review fixes**
- **Video call stutter / latency (server SFU)**: `sfu-ws` on HK-2 never read RTCP, so Pion's default interceptors were inert — subscriber NACKs were never answered (no retransmission) and PLI/FIR from decoders never reached the publisher (only the every-3-seconds room-wide keyframe request), so one lost packet froze the picture until the next keyframe. Each sender now continuously runs `ReadRTCP()` (enabling NACK retransmission and forwarding PLI/FIR per track back to the publisher with 500 ms coalescing), and receiver RTCP is drained too; the client sets `jitterBufferTarget = 0` / `playoutDelayHint = 0` on remote receivers to shrink playout buffering
- **P2P remote stream parity with SFU**: non-SFU `pc.ontrack` now accumulates every remote track into one `MediaStream` too (no more tracks overwriting each other when the SDP lacks msid), with the same low-latency receiver settings
- **Hang-up button off-screen on phones**: the call control bar is split into two wrap-capable rows (status / route / remaining time on the first, quality and action buttons on the second) and the floating window gets `max-width: calc(100vw - 8px)`, so the hang-up button is no longer clipped by `overflow: hidden` on narrow screens
- **Logout on refresh / failed conversation load**: when `fetchMe` gets a 401 but localStorage already holds a newer token (multi-tab / web + PC client), it retries once with the latest token instead of wiping the fresh session; the initial `fetchMe` retries 5 times (~4.2 s backoff) and, if it still fails, keeps retrying in the background up to 10 times (1 s→5 s) so transient CDN/network failures self-heal instead of leaving the half-dead "failed to load conversations" page
- **Auto-quality hardening**: applying video quality never rejects now and reports success (rolling back the auto tier and showing "Failed to apply the video quality, keeping the previous setting" on failure); `canUpgradeTo` rejects targets not strictly higher than the current tier
- **AI review items**: 16 KB generosity cap on ciphertext in reply briefs (oversized returns an empty snapshot; clients fall back to the local message or placeholder); reply-brief decryption writes through a `reactive()` proxy and clears the snapshot when the local quoted message body is empty; the echo path falls back to `reactiveTarget(confirmed)`; decryption sink failures are logged; `voicegw.Issue` gets a 4 s total budget (worst case no longer slower than before); the admin/owner call-quota exemption is consolidated into `model.User.CallQuotaExempt()`; `sfu.ts` registers the `ended` listener only on first track add; design docs now document `call.sfu` / `call.switch` / `call.transport` / `call.diag` frames

**Encrypted conversations showed "cannot be decrypted on this device" in reply quotes** — the quoted message itself decrypted fine, but its quote block never did
- **Root cause**: when `AttachReply` built the reply brief on the server it truncated the referenced message content to 60 runes plus "…" like plain text. In E2EE conversations that content is a full ciphertext envelope (`enc1./enc2.…`); truncating it corrupts the ciphertext so it can never be decrypted and the quote block falls back to the placeholder — while the referenced message itself decrypted fine because it carries the intact envelope
- **Server**: `AttachReply` now uses `replyBriefContent()`: recalled / admin-deleted messages still yield an empty string; **`enc1./enc2.` ciphertext is forwarded verbatim without truncation** (the client decrypts it and then applies the preview rule); plain text is still truncated to 60 runes plus an ellipsis. Added unit tests for `replyBriefContent` (ciphertext untouched / recalled empty / long truncated / short unchanged)
- **Client**: `decryptReplyBrief()` now follows the **local referenced message** first (plaintext → build the 60-rune preview directly; still decrypting → share the message body's decrypt job instead of decrypting twice), so quotes whose snapshots were truncated by the old server or cached locally recover too; only when the referenced message is not loaded locally does it fall back to decrypting the full ciphertext carried in the brief. Added `quotePreviewText()` (rune-counted, same rule as the server) with unit tests, and edit updates now use it as well

**False "no answer" at 60 s after answering ends a connected call; steadier auto-quality decisions** — the callee ring timeout is now cancelled on accept, and auto quality no longer stalls when no bandwidth estimate is available
- **False "No answer" 60 s after answering**: the 60 s ring timeout (`incomingTimer`) started on `call.incoming` was never cleared in `accept()`, so an established call would be hung up at the 60 s mark by the stale timer calling `finish('timeout')` and show "No answer" (call records stop just under 60 s, e.g. 00:57); `accept()` now clears the ring timer immediately, and the timeout callback only ends the call when `state === 'incoming'`, so a connected call can never be terminated this way again
- **More reliable auto-quality notifications and upgrades**: the upgrade threshold is relaxed from 1.5× to 1.25× the target tier bitrate (720P needs ~1.9 Mbps, 1080P ~3.8 Mbps); the sampler now also derives actual sent/received video bitrate from `outbound-rtp.bytesSent` / `inbound-rtp.bytesReceived` deltas and folds receive-side loss into the decision — when neither `availableOutgoingBitrate` nor `downlink` is available (some mobile browsers / SFUs without bandwidth feedback), a tier whose sender already runs at 75% of its cap without a bandwidth limitation is treated as saturated and probed one tier up (if it then struggles, the next sample downgrades immediately with a 20 s cooldown); quality-change toasts are emitted before applying constraints so they are not delayed or lost while `applyConstraints` runs

**Video call records shown as voice calls, logout on refresh, laggy relayed video and relay failure retry** — fix call record media type display, stop stale sessions from wiping fresh logins, tune the SFU video path and add a 10-attempt retry with fault attribution
- **Video call records displayed as "Voice call"**: the server always stored the correct `mediaType` (`video`); the call record card, conversation preview and search preview hardcoded `call.recordTitle`. They now pick "Voice call / Video call" from the record's `mediaType`, and video records use a camera icon
- **Logout on refresh (multi-tab / web + PC client)**: when an old session was revoked or logged out, its late 401 responses and WS `kicked` frames unconditionally cleared the token in localStorage and called the logout endpoint — wiping/revoking the fresh token written by a new login elsewhere (refresh lost the session, conversations failed to load). 401 handling now only acts on requests made with the current token (`handleUnauthorized(usedToken)`), `auth.logout()` only clears and revokes its own token, and an old tab receiving `kicked` reloads into the newer session when localStorage already holds a different token; the initial `fetchMe` retries 3 times on network jitter/timeouts/5xx/429 before showing "failed to load conversations"
- **High-latency relayed video / only one side clear**: SFU media no longer forces TURN relay (`forceRelay: false` — direct SFU public candidates first, TURN only as fallback), avoiding the extra hop through the co-located coturn that doubled bandwidth and queued packets; the SFU video sender is capped at 800 kbps with `maintain-framerate`
- **Server-relay retry up to 10 times with both-side notices and fault attribution**: an SFU failure/disconnect no longer ends the call immediately — it retries up to 10 times (10 s per-attempt timeout), showing "retrying (n/10)" in the floating panel's status line and letting the peer show the same progress via the new `call.diag` frame (no toast per retry — the final notice card only appears after all 10 fail); only after 10 failures do both sides exchange diagnostics (TURN relay candidate reachable, probe latency, health score, reason code), apply one shared rule to pick the faulty side and show the final notices: the innocent side sees "reason + the problem is on {name} + not your fault, send this to the person you called"; the faulty side sees "reason + the problem is yours + send this to the admin/owner" with a NAT test link (https://17nas.com/nat-test.php); the notice stays after hangup until dismissed
- **Contracts**: added `call.diag` (client/server) samples and schema to `contracts/ws-frames.json` / `ws-frames.schema.json` with refreshed fingerprints; `proto.ts` updated; new unit tests for fault attribution and the 401 race

**E2EE messages stuck on "Decrypting…" and quoted text showing ciphertext**: fix history decryption not re-rendering the UI, older pages never being decrypted, and reply briefs rendering raw ciphertext
- **Decryption writes never triggered a re-render (root cause)**: messages merged from server pages / local cache are plain objects; when async decryption wrote the plaintext back into the plain object Vue saw no set, so bubbles stayed on "Decrypting…" forever (only realtime messages refreshed) — perceived as extremely slow decryption; the message index (`indexMsg`) and merge target now always use the reactive proxy (`reactiveTarget`), so decrypted text renders immediately
- **Quotes showed `enc1./enc2.` ciphertext**: the server `AttachReply` brief carries the referenced message's current content (ciphertext in encrypted conversations) and the frontend never handled it; new `decryptReplyBrief()` decrypts reply briefs alongside the message (shows "Decrypting…" while pending, empty on failure with a render fallback) and is wired into bubbles, local reply bar, agent replies, edit pushes and history pages
- **Loading older history never decrypted**: `loadMore` only merged the list without starting decryption; older pages now decrypt message-by-message with history priority just like the first page
- **Render guards**: `MessageRow` now uses `isEncrypted` for both body and quote checks (covers enc1. and enc2.), so unresolved ciphertext only shows a placeholder and raw ciphertext is never rendered; one failing sink no longer blocks the rest of the batch

**Call quota display, black remote video and voice server connectivity fixes**
- **Admins/owner now show "Unlimited" call time**: the admin "Voice / Video call time" dialog still computed "6 hours remaining" from the site defaults for admins and the owner, contradicting the "admins and the owner are exempt" rule; the admin quota endpoint now applies the same role exemption as `/api/call/quota` and WS settlement (`IsOwner || Role == admin`), so voice, video and total remaining are all flagged `unlimited` and the dialog shows "Unlimited" while still reporting used time
- **Black remote video in video calls**: in SFU mode the remote audio and video tracks fire `ontrack` separately, and each callback overwrote `<video>.srcObject` with `e.streams[0]`, so the last assignment left only the audio track (or, when the SDP has no msid, audio and video lived in two different `MediaStream`s overwriting each other) — both cameras were on yet both sides saw a black frame; the SFU session now collects every remote track into one `MediaStream` (removed on `ended`), `CallOverlay` attaches it to `<video>` / `<audio>` through a single `attachRemoteStream()` helper, re-binds automatically when the element is recreated (media type switch, entering/leaving the separate window) and calls `play()` explicitly for iOS Safari and autoplay policies; clicking the remote video resumes playback
- **Some users could not connect to the voice call server**: the TURN credential gateway `voice-gw` on HK-2 was a single-threaded `HTTPServer` without socket timeouts; once a scanner or slow connection occupied it the whole gateway stalled (even nginx connections to 8099 sat in the backlog) and `/api/call/config` sign requests timed out after 5 s → no TURN credentials, forced relay downgraded to direct, and users behind symmetric NAT / carrier networks could not connect at all; the gateway now uses `ThreadingHTTPServer` with read/write timeouts, a request body limit, only `/health` and `/issue`, and listens on `127.0.0.1` only; the main server `voicegw` client uses a 3 s timeout and retries once on transport errors / 5xx (never on 4xx)
- **Call records were never saved**: the call record `client_msg_id` was `call-` + a 36-char UUID = 41 chars, exceeding `VARCHAR(36)` and failing with `Data too long for column 'client_msg_id'`, so no call record message ever appeared; the key is now compressed to at most 36 chars (UUID without dashes, otherwise truncation + short hash) while staying idempotent per callId
- **Tests**: added unit tests for admin quota exemption / regular-user limits, `voicegw` retry on 5xx and no retry on 4xx, and call record idempotency key width/uniqueness

**SFU call review fixes and room isolation** — fix double audio, timer leak and leaked SFU connection after hangup, and add per-call room token auth for SFU
- `CallOverlay`: the SFU remote stream is attached only to `<video>` (no longer also to `<audio>`, which played audio twice); `enterActive` has an idempotent guard and clears any existing timer so a late `connected` cannot revive an ended call; `cleanup` aborts an in-progress SFU handshake via `AbortController` and the WebSocket handshake times out after 15 seconds
- `sfutoken`: the main server signs a short-lived HMAC token bound to the `callId` for every video call; the `call.sfu` frame is sent only to the caller and the answering device of that call; the frontend appends the token to the SFU URL (`?token=`); the SFU server on HK-2 verifies the token and isolates tracks per `room`, rejecting missing/invalid/expired tokens with 401
- Admin `callSfuUrl` is now a pointer field: an old frontend sending a full PUT without it keeps the stored value instead of clearing it

**Frontend UI polish pass** — page-by-page screenshot audit of the web app and marketing site fixed visibility, alignment and duplicate-copy issues
- **Forgot-password stepper**: the active step number badge used `--td-brand-color-light` (near-white in light mode), making the white `1` invisible; switched to `--td-brand-color-hover` for contrast in both themes
- **Settings anchor nav and scroll spy**: clicking a near-bottom anchor (e.g. Plugins) let the bottom-of-page rule steal the highlight for Danger zone; clicking now pins the target until the user wheels / touches / uses scroll keys, `scroll-margin-top` 72→60 hides the previous card peek, and the duplicated “About” group title became “Other”
- **Sessions empty state**: `v-else-if="!sessionsLoading"` was chained to the “show more” branch, so 1–3 sessions still showed “No sessions yet”; it is now an independent `v-if="!sessions.length && !sessionsLoading"`
- **Upload cache button copy**: the “Clear upload file cache” row used the generic “Clear local cache” label; added `settings.uploadCacheClearBtn` (清空上传缓存 / Clear upload cache)
- **Admin tables and mobile layout**: user-table action column widened 300→560 with 4→6px gaps so six actions (including call time) no longer wrap; audit action column 120→170, target 140→160, 20+ previously raw action ids mapped to labels (plugin install/update, server plugins, ownership transfer, E2EE, update channel, GitHub config, …) with ellipsis for overlong names; mobile announcement input no longer collapses to 20px and overlaps the button (`flex: none` in column mode, decorative icon hidden); ownership banner title no longer breaks into two lines; removed the duplicate hint in the plugin aggregation panel
- **Standalone pages unified**: `/join/:token` and `/qr/:token` now use the same `AuthScene` background + narrow container + brand-row card + QuickPrefs as login / SSO callback; QR confirm fetches `/api/me` so a fresh page load no longer shows an empty account, and the confirm copy breaks into two lines instead of splitting the name
- **Mobile chat width**: below 768px the 56px icon rail is hidden while a conversation is open (back via the message-header button), giving bubbles and the composer the full width (`docs/frontend/前端技术方案.md` §8.9 updated)
- **Website plugin market header**: `.mkt__head` gets `display: block` so the title is no longer pushed to the centre by the three-part `mc-page-head` flex
- **Verified with**: page-by-page screenshot audit (login/register/forgot/QR/join/maintenance/chat light+dark/settings/admin tabs/website pages); `npm run type-check`, `oxlint`, `eslint`, `npm test` (51 files, 507 tests), `npm run build`, plus website `type-check` / `build`

**Overlay layering and tooltip positioning fixes** — pressing Esc in a nested overlay closed the layer underneath too, dropdowns inside modals were hidden behind the mask, and tooltips near the top edge were clipped by the viewport
- `useOverlay.ts` now has a shared overlay layer stack (`registerOverlay` / `unregisterOverlay` / `isTopOverlay` / `isTopModal`): `UiDialog`, `UiDrawer`, `UiPopup` and `UiDialogHost` all register; Esc closes only the topmost layer and only the topmost modal owns the Tab focus trap
- `UiDialogHost` (global confirm) now locks body scroll, traps focus and restores focus on close, so a confirm over a drawer no longer closes the drawer on Esc
- `UiPopup` z-index raised from 2000 to 2700 so `UiSelect` dropdowns inside modals such as `AgentManagerDialog` / `DetailPanel` are no longer covered by the mask
- `UiTooltip` flips below the anchor when there is not enough room above, clamps horizontally to the viewport and wraps long text (the quick-prefs buttons in the auth page no longer clip their tooltip off-screen)
- `UiSelect` initializes the keyboard-highlighted option when opened by mouse, so pressing Enter right after clicking selects it
- Added an E2E viewport-bounds assertion for tooltips and Vitest unit tests for the overlay stack

**Fixed voice calls failing to connect after enabling forced relay** — the site owner had entered a bare hostname (`xmh`) as the voice gateway URL, so voicegw TURN credential issuance failed every time; `/api/call/config` then only returned STUN while forced relay requires `iceTransportPolicy=relay`, leaving the browser with no relay candidates and the call never connecting
- **Precondition for forced relay**: `/api/call/config` now decides via `resolveForceRelay` and no longer returns `forceRelay=true` when no TURN credential was issued (falls back to direct/P2P), returning `forceRelayUnavailable: true` so the front end can notify the user instead of silently failing
- **Validate the gateway URL on save**: `callVoiceGwUrl` must be an absolute `http://` or `https://` URL with a hostname; bare hostnames or typos are rejected with a format hint
- **Front-end notice**: direct and group calls notify the user when `forceRelayUnavailable` is returned (later refined to: retry silently, fall back to SFU server relay when available, and only show the reason-based final notice card when relay truly cannot be established; see the entries above)

**Fix broken brand icon on login, empty chat and website nav** — `<img>` pointing directly at `favicon.ico` fails to decode ICO in Chromium (`naturalWidth=0`), so the login card, forgot-password, SSO callback, empty chat state and website nav/footer showed the browser broken-image placeholder
- Switched all brand marks to `icon-192.png` (displayed at 32/22px, scaled by the browser): `ChatLayout.vue`, `AuthView.vue`, `ForgotView.vue` and `SsoCallbackView.vue` now use `${BASE_URL}icon-192.png`
- Added `website/public/icon-192.png` and updated `SiteNav.vue` / `SiteFooter.vue` to use `/icon-192.png`
- Added an E2E smoke assertion that the brand image decodes (`naturalWidth > 0`) to prevent regressions

**Group call concurrency safety and E2EE preview fixes** — fixed concurrent map access in group call state, group call duration not counted toward quota, and ciphertext/placeholder text leaking into sidebar previews on encrypted edits/deletes
- **Group call concurrent crash**: `groupCallManager`'s `calls`/`members` maps had no lock, so concurrent join/leave/relay from multiple WS read loops could trigger Go's `concurrent map read and map write` fatal error; all access is now under a mutex, callers receive member snapshots, and member snapshots are sorted by userId
- **Group call quota not recorded**: joining a group call checked remaining quota but never wrote usage on leave/disconnect; each member's duration is now settled on leave using their join time (same path as single-call `recordCallUsageForUser`)
- **E2EE edit/delete preview leak**: encrypted `message_update` synchronously wrote `enc2.` into the conversation `lastMessagePreview` and composer, and the decrypt placeholder "decrypting…" briefly entered previews/reply snapshots; admin deletion of the last message could also write ciphertext or a local optimistic negative id into `lastMessageId`. Ciphertext now shows an encrypted placeholder and only fills preview/reply/editor after real plaintext is decrypted; deletion scans backward for the latest persisted message
- **WS listener isolation**: an exception in a plugin host `onFrame` listener no longer aborts the main state machine for that frame

**Voice/video calls could not access microphone and camera** — the nginx `Permissions-Policy` response header used empty lists `camera=()` / `microphone=()`, which disables the feature for every origin (including this site), so browsers rejected `getUserMedia` before even showing the permission prompt
- Changed the three `Permissions-Policy` lines in `deploy/nginx.conf.example` and `deploy/nginx.compose.conf` to `geolocation=(), camera=(self), microphone=(self)`, with a comment explaining that empty lists must not be used
- **Capture inside the user gesture on mobile**: `CallOverlay.startCall/accept` and `GroupCallOverlay.startGroupCall` now call `getUserMedia` inside the click gesture before awaiting the ICE config; iOS Safari and some Android browsers drop the gesture after a network await, so the previous order was rejected with `NotAllowedError`
- **Specific error messages**: added `classifyMediaError()` (`web/src/components/call/logic.ts`) which maps `DOMException.name` to denied permission / no device / device busy / insecure context / unsupported / unknown; calls and voice recording share these messages instead of the generic "check browser permissions"

**Upload timeout and cancellation hardening** — half-open connections no longer leave the upload card stuck in "uploading", and cancelling now aborts presign / confirm requests too
- **XHR upload timeout**: `uploadWithProgress` now sets `xhr.timeout` (300s default, overridable per call) so `ontimeout` actually fires; timeouts are treated as retryable network failures and surface a readable message after retries (`upload.timeout` / `upload.networkFailed` keys added)
- **PUT direct-upload timeout**: `putToPresigned`'s fetch now aborts on timeout (same 300s default) and maps to a retryable network error instead of hanging forever
- **Cancellation reaches presign / confirm**: `requestPresign` / `confirmUpload` accept an `AbortSignal`; cancelling an upload card aborts in-flight presign and confirm requests and propagates `AbortError` instead of swallowing it as "direct upload failed"
- **Unified HTTP exit**: presign / confirm now go through `rawFetch` (device headers, 15s timeout, 401 clears login state and redirects); a 401 during direct upload propagates instead of being masked as a direct-upload failure that falls back to relay

**Kernel concurrency and hot-path hardening** — concurrent 401s clean up and redirect only once, an explicit WS disconnect is no longer re-armed by reconnect, and the upload card no longer re-renders on every progress event
- **Single-flight 401**: `request()` / `rawFetch()` share `handleUnauthorized()`; multiple concurrent 401s from the same expired session clear the token, invoke the auth-store callback and redirect only once; a newly written token resets the flag so the next expired session is handled again
- **WS reconnect race**: if the handshake-failure threshold callback calls `disconnect()` synchronously (probe confirms the session was kicked), `onclose` no longer schedules a reconnect; both the `scheduleReconnect()` entry and its timer callback check `closedByUser`
- **Upload progress throttling**: progress events are deduplicated by integer percent, so reactive `loaded` / `percent` are not rewritten within the same percent (the initial `loaded=0` is exempt) and late events outside the uploading state are ignored; upload card re-renders drop to at most once per 1%

### Changed

**Kernel layering cleanup: the upload layer no longer depends on app-layer modules** — `core/network/upload` stops statically importing stores / composables / i18n, removing the `http ↔ upload` circular dependency
- **Dependency injection**: new `core/network/upload/deps.ts` (`configureUploadDeps`); the site's relay-fallback switch, upload messages and local Blob cache are injected from `main.ts` at startup, with conservative Chinese defaults when not injected
- **Upload entry moved down**: `http.upload` (only used by `mediaApi.upload`) becomes `uploadForm` in the upload layer, leaving `http.ts` as pure REST transport; the upload layer reads the auth token from the unified exit directly, so the setter injection is gone
- **Stricter gate**: `scripts/check-layers.mjs` now also rejects static imports of app-layer modules (stores / composables / i18n / components / views / features / router) from `core/`, enforced in the frontend CI job
- **Tests**: upload unit tests drop the i18n / stores / uploadCache mocks and add 9 cases for timeouts, cancellation and unified 401 handling; `npm test` 48 files / 472 tests, type-check, oxlint / eslint and build all green, contract fingerprints unchanged

**Kernel slimming (phase 1): REST use-case registry moved out of core** — `core/network/endpoints/` moved to `web/src/api/` (`@/api` barrel); the kernel keeps only transport primitives (`http` / `ws` / `uuid` / `safeRedirect`)
- **Move**: 10 source files (`index/types/paths/auth/user/chat/agent/plugin/admin/site`) moved with their test; internal `../http` imports now use `@/core/network/http`; `chat.ts` keeps `uploadForm` from `@/core/network/upload` for now (moves to `api/upload` in the next phase)
- **No logic change outside paths**: 38 stores / composables / components / views / tests only switch `@/core/network/endpoints` to `@/api`; the `paths.test.ts` mock now targets `@/core/network/http`
- **Stricter gate**: `scripts/check-layers.mjs` now uses an allowlist `LAYER_RULES` — `core/` may only depend on `core/` and `types/`, and the new `api/` layer may only depend on `api/` / `core/` / `types/` (neither may statically import optional or app layers); probes for all three violations are rejected

**Kernel slimming (phase 2): upload layer moved into the API layer** — `core/network/upload/` moved to `web/src/api/upload/`; the kernel now holds only transport primitives (`http` / `ws` / `uuid` / `safeRedirect`, ~650 lines)
- **Move**: 9 files (`deps/env/index/index.test/presign/retry/task/tracked/xhr`) moved; internal `../http` imports now use `@/core/network/http`
- **Three call sites**: `api/chat.ts` (`uploadForm`, clearing the cross-layer import left by phase 1), `components/chat/UploadProgressStack.vue`, and `main.ts` (`configureUploadDeps` now from `./api/upload`)
- **Gate unchanged**: `api/upload` only depends on `api/` / `core/` / `types/` plus `vue`, matching the existing allowlist; `npm test` 48 files / 476 tests, type-check, oxlint / eslint, build (gzip 387.8 KB) and contracts all green

**Kernel slimming (phase 3): cache primitives and byte helpers demoted** — `core/storage/` moved to `lib/storage/`, `core/codec/bytes.ts` moved to `optional/e2ee/bytes.ts`; the kernel is now 6 files (`network/{http,ws,uuid,safeRedirect}` + `message/{envelope,agentEnvelope}`, ~648 lines)
- **Cache primitives**: `idb.ts` / `boundedCache.ts` and their two test files moved with `git mv` to `web/src/lib/storage/`; 5 call sites (`VoiceMessage.vue`, `voiceWaveform.ts`, `uploadCache.ts`, `videoPosterCache.ts`, `messageCache.ts`) now import `@/lib/storage/*`; `lib/` is outside the `core/` / `api/` allowlist, so the gate needs no code change
- **Byte helpers**: `bytes.ts` moved into `optional/e2ee/` (E2EE is the only consumer); `optional/e2ee/{conversation,identity,message,crypto.test}.ts` use `./bytes`, and `stores/e2ee.ts` plus its test use `@/optional/e2ee/bytes` (reusing the existing `ALLOW` exemption)
- **Verification**: `npm test` 48 files / 476 tests, type-check, oxlint / eslint, build (gzip 387.8 KB), contracts and `check-layers` all green

**Kernel slimming (phase 4): http transport layer de-businessified** — UA parsing, device ID and version were moved out of `core/network/http.ts` into `lib/clientIdentity.ts` and injected as request headers by `main.ts` via `configureHttpDeps()`
- **Extraction**: `detectClientType` / `getDeviceId` / `CLIENT_IDENTITY` / `clientRequestHeaders` moved to `web/src/lib/clientIdentity.ts` (`appVersion` read from `package.json`); `http.ts` no longer touches `navigator`, `localStorage` or `package.json` and keeps only transport logic
- **Injection**: `configureHttpDeps({ clientHeaders })` stores a copy of the headers shared by `request()` and `rawFetch()`; without injection (e.g. unit tests) no `X-Client-*` headers are sent; `main.ts` wires it before `app.use(pinia)`; `stores/ws.ts` imports `CLIENT_IDENTITY` from `@/lib/clientIdentity`
- **Tests**: new `lib/clientIdentity.test.ts` (7 cases: UA parsing, device ID persistence and fallback, header generation); `http.test.ts` adds 3 injection cases (no headers without injection, shared by `request()` / `rawFetch()`, copied on injection); the presign case in `api/upload/index.test.ts` injects headers explicitly before asserting; `npm test` 49 files / 486 tests, type-check, oxlint / eslint, build (gzip 388.6 KB), contracts and `check-layers` all green

**Layering decoupling: frontend app-layer reverse dependencies closed + backend layering gate** — removes the reverse imports from `stores` / `composables` to `components`, extends the frontend gate to app layers, and adds a Go package dependency check
- **Narrow toast interface**: new `lib/notice.ts` (`setNoticeHandler`); `main.ts` registers `MessagePlugin`; `stores/ws.ts`, `stores/conversations.ts` and `composables/usePluginHost.ts` now depend on `@/lib/notice` instead of importing `@/components/ui/feedback`
- **Pure rules moved down**: `components/chat/messageRules.ts` and its test move to `lib/messageRules.ts`; `stores/conversations.ts` and the chat components/helpers import `@/lib/messageRules`
- **Frontend gate extended**: `scripts/check-layers.mjs` `LAYER_RULES` gains a `lib` allowlist and reverse constraints for `stores` / `composables` / `components` (must not depend on components / views / router / features, etc.); probes for four kinds of violations are rejected
- **Backend layering gate**: new `scripts/check-layers-server.mjs` (214 Go files) checks api cross-domain imports / service→Gin / store→net/http / model as a leaf / platform packages, wired into the CI `repo` job and the pre-push common group; `server/internal/README.md` updated
- **Tests**: new `lib/notice.test.ts` (3 cases); `npm test` 50 files / 494 tests, type-check, oxlint / eslint, build (gzip 389.5 KB), contracts and both `check-layers` scripts all green

### Docs

**Changelog slimmed with per-version archives** — `CHANGELOG.md` now keeps the full `[Unreleased]` entries and summaries for released versions; full per-version records moved to `docs/changelog/` (English mirror records in `docs/changelog/en/`)
- **Summary rules**: each category keeps headline items (max 8, with "…and N more in the full record") and every version ends with a full-record link; archived files use `# Changelog detail · v<version> (date)`, promote `###` to `##` and rewrite in-repo relative links for the folder depth
- **Checks & site links**: `website/scripts/check-docs-sync.mjs` exempts `docs/changelog/` from site-mapping and dead-link checks (historical snapshots); `DocsView.vue` rewrites unmapped repo `docs/` md links to GitHub blob URLs so archive links work on the website
- **Convention**: see `docs/changelog/README.md` (on release, archive the full unreleased entry, then add the summary to the main file)

## [0.19.0] - 2026-12-30

### Added

- Group voice calls (mesh)

### Fixed

- Lost styles in the admin settings panel (ops card text squeezed together)
- Voice servers are now configurable in the admin panel

Full record: [docs/changelog/en/0.19.0.md](docs/changelog/en/0.19.0.md)

## [0.18.0] - 2026-12-30

### Added

- Automatic pre-release on every PR merged into main
- One-command local dev `scripts/dev.mjs` (backend hot reload)
- One-shot pre-push self-check `scripts/pre-push-check.sh`
- Voice calls: TURN credential gateway and monthly talk-time quota
- Voice message waveform and drag-to-seek
- More usable “plugin settings” in the plugin manager drawer
- Website docs reader: on-page contents / heading anchors / code copy / sidebar filter
- Detailed GitHub Actions workflow logs

### Fixed

- Frontend kernel (`web/src/core`) hardening: request cancellation, upload and storage boundary cleanup
- agentd (Rust pilot): the output cap was misreported as "execution failed", and shutdown cut running tools off
- AI PR review no longer goes red on a single network blip
- Mobile (<768) usability pass on the chat page

### Performance

- Faster AI PR review: tier by production code, shrink reviewed diff, cut gateway wait
- Faster WS connection recovery and E2EE decrypt hot path
- Frontend kernel local cache skips repeated parsing (`core/storage/boundedCache`)
- AI PR Review upgraded to Gatekeeper 0.9.4
- Risk-tiered reasoning for AI PR Review
- Faster PR gate and CI
- Faster local self-check and unit-test reruns
- Gatekeeper deep (second) review now runs only on high-risk paths
- …and 3 more in the full record

### Refactored

- Naive UI removed from the web app; the UI layer is fully in-house
- Kernel slimming: E2EE and the on-device Agent moved down to an optional layer (`web/src/optional/`)
- Two oversized modules split up

Full record: [docs/changelog/en/0.18.0.md](docs/changelog/en/0.18.0.md)

## [0.16.0261226] - 2026-12-26

### Fixed

- Direct chats could not disable end-to-end encryption
- Outbox lease reclaim did not bump the attempt counter
- Unbounded offline Web Push concurrency
- End-to-end encryption P0 correctness and security fixes
- End-to-end encryption legacy ciphertext compatibility
- Video volume zero
- Dependency security upgrades

### Added

- Website homepage polish
- Versioned conversation key rotation (enc2 envelope)
- End-to-end encryption local experience

### Performance

- Backend auth hot path no longer reflects (≈2.1x)
- Backend rate-limit table drops its global mutex (6.5x at 8 cores)
- Backend send path saves one database round trip (1.76x)
- End-to-end encryption decryption hot path
- Message-merge hot path
- Local message search
- Sidebar ordering

### Refactoring

- Oversized backend files split by responsibility (no behaviour change)
- Frontend network layer moved home
- Conversation store split by responsibility
- Conversation-rule tests added
- Endpoint layer split by domain
- Unified local-cache opening
- Version logic tests added

Full record: [docs/changelog/en/0.16.0261226.md](docs/changelog/en/0.16.0261226.md)

## [0.16.0] - 2026-12-20

### Fixed

- Shared caching of API responses left admin lists empty, produced "the server returned an unparsable response", and showed other accounts' default avatars
- Video first frame re-downloaded the whole file on every refresh
- Thenable warning from the cache queue

### Added

- Volume control for inline video preview

Full record: [docs/changelog/en/0.16.0.md](docs/changelog/en/0.16.0.md)

## [0.15.0] - 2026-12-19

### Fixed

- Code-review-fix PR gates (#162 rebase + regressions)
- Cross-client auth and documentation alignment (QR `bind` token / 2FA email code / E2EE escrow wording)
- Docs aligned with the code (migration version / auto-update default)
- Go toolchain and x/net upgraded, five known vulnerabilities fixed and govulncheck added to CI
- staticcheck wired into CI, and the 12 findings it reported are fixed
- AI review upgraded to Gatekeeper 0.9.2 and model switched to `sensenova-6.9-flash`
- Object storage direct uploads failed through the CDN domain (400 / 403 / `ERR_HTTP2_PROTOCOL_ERROR`)
- The per-user E2EE switch and identity panel are gone
- …and 16 more in the full record

### Added

- WS contract gains a JSON Schema, validated per frame in CI
- Optional single-binary deployment (`-tags embedweb`)
- Reusable video first-frame poster utility
- Three-client sync (gates / contracts / E2EE behavior)
- HTTP/2 and HTTP/3 (QUIC) deployment support
- Frontend Playwright browser smoke tests wired into CI
- Video auto-load preference and memory guard
- Liveness / readiness probes split
- …and 15 more in the full record

### Changed

- Web UI component library switched from TDesign to Naive UI

### Performance

- Route-level request latency histogram
- Duration metrics upgraded from sum/count to Prometheus histograms
- Conversation sidebar virtualization
- E2EE history no longer fetches the same key repeatedly
- Scroll-to-bottom requests are coalesced per frame
- WS fanout skips offline users
- WS send path saves another 1–2 database round trips
- Low-frequency chat dialogs load on demand
- …and 9 more in the full record

Full record: [docs/changelog/en/0.15.0.md](docs/changelog/en/0.15.0.md)

## [0.14.0] - 2026-12-16

### Fixed

- E2EE table names did not match migrations
- Gatekeeper budget too small for large PRs
- E2EE conversation column mismatch
- Reconnect backfill no longer misreads global ID gaps
- Full jitter on WS reconnect
- Graceful shutdown sends an explicit WS drain code
- `/api/site` cache no longer lags config changes
- Sidebar search results use real buttons
- …and 34 more in the full record

### Added

- Single-host 10k-connection baseline tool
- Agent conversation runtime (P0)
- Agent audit chain (P1, first slice)
- Agent tool approval (P1, third slice)
- Agent WASM sandbox agentd (P2)
- Agent SLO metrics (P5, first slice)
- On-device Agent (P4)
- Agent market deep link (P5, second slice)
- …and 8 more in the full record

### Changed

- AI review upgraded to Gatekeeper 0.9.1 and switched to SenseNova
- Full two-pass review + three-vote critical check
- Multi-instance covers rate limiting and kicks only
- AI review upgraded to Gatekeeper 0.7.2
- AI review upgraded to Gatekeeper 0.7.5 with 524-timeout tuning
- AI review upgraded to Gatekeeper 0.7.7 with a whole-run timeout cap
- AI review upgraded to Gatekeeper 0.7.9 and tuned for un-disable-able thinking
- AI review upgraded to Gatekeeper 0.8.0 with path-conditional second pass
- …and 9 more in the full record

### Performance

- E2EE crypto loads on demand
- Message hot path drops full rune conversion
- Plugin host now loads on demand
- WS sweep reuses one lookup per round
- Login QR library loads on demand
- Merge-forward card loads on demand
- Session activity writes no longer read back
- WS handshake uses one lightweight JOIN
- …and 23 more in the full record

### Security hardening

- E2EE identity hardening
- Plugin host and outbound requests
- Uploads and endpoints
- Admin key echo
- Auto-update is off by default and update sources must be https
- WASM memory capped at 256 MiB per instance
- In-memory limiter evicts by last access
- Installer validates the database password charset
- …and 8 more in the full record

### Project structure

- `api/admin` split by responsibility
- Docs split by domain
- Docs checks in CI
- Tests relocated
- Frontend views grouped
- WASM examples moved
- Backend boundary doc
- Backend split into domain packages (Phase 2)
- …and 5 more in the full record

### New Features

- Live source rebuild uses a throwaway workspace
- Marketplace "Install in app" loop
- Market metadata single source of truth
- Upgrade version transition visible
- Emoji reactions enabled
- Tencent Cloud SES mail transport
- AI PR review via GitHub Actions
- AI review auto-merge
- …and 1 more in the full record

### Docs & collaboration

- Added "Git Development & Commit Rules"
- Git workflow now covers branches & PRs
- Added Code review skills
- Added Email templates

### Fixes

- All login paths enforce two-factor authentication
- Recovery codes and 2FA copy
- All upload kinds can go directly to object storage
- File URLs use the configured CDN domain
- Upload progress card adapts to light/dark themes
- Admin permission boundaries
- Migrations can no longer be silently skipped
- Recall and unread adjustment are atomic
- …and 25 more in the full record

### Code structure cleanup (refactor only)

- Frontend time formatting consolidated
- Avatar fallback colours constantised
- Backend handler helpers consolidated
- Text truncation moved to a leaf package

### Refactoring and decoupling

- Friend domain business rules moved into the kernel
- Conversation lifecycle rules moved into the kernel
- Group moderation rules moved into the kernel
- User governance rules moved into the kernel

### Observability and robustness

- Server-side logs for previously silent failures
- Plugin outbound errors no longer leak internals
- Docker Compose health check
- Token cleanup continued
- Pure-logic unit tests added

### Admin call toggle

- Added a site setting `site.callEnabled` (default on): admins can turn voice/video calls off in Admin → System settings → Site info with a UiSwitch.
- When off, three layers enforce it: the frontend hides both call entries, `GET /api/call/config` returns 403, and all `call.*` WS signaling is rejected with an `error` frame — not just a hidden button.
- The admin API accepts the field as a pointer, so older frontends doing a full settings PUT (without the field) keep the existing value instead of accidentally disabling calls. `/api/site` exposes `call.enabled` for frontend consumption.

### Voice calls

- Added a "Voice call" entry next to the video button in single-chat view, using the same `call.*` signaling with `mediaType:'audio'`.
- Voice mode requests only microphone permission (no camera), shows the peer's avatar instead of a blank video area, and plays the remote audio track through a hidden `<audio>` element; `ontrack` dispatches by track kind.
- Backend now normalizes `mediaType` to audio/video (unknown values fall back to audio), with an end-to-end test covering voice invites.
- Added zh/en `call.startAudio` / `call.startVideo` strings.

### Video call review fixes

- H1 callee could not reply with answer
- H2 duplicate callId
- H3 timer race
- H4 stale state on disconnect

### One-to-one video calls (WebRTC)

- End-to-end audio/video calls
- Incoming dialog + in-call floating window
- Deployable ICE config
- Boundary

### Docs and contract alignment

- `API文档.md` adds 8 implemented endpoint groups
- Design doc §8.3 SDK permission table updated to v5
- Frontend contract fields added

### Functionality gap fixes

- SDK v5 permission allowlist
- nginx examples adapted to `/app/`
- Docs site broken links
- Plugin market
- WS contract alignment

### Architecture decoupling and horizontal-scaling groundwork

- Unified REST rate limiting on shared quotas
- Cross-instance kick broadcast
- Atomic rate-limit counting
- More business rules in the core service
- Frontend cross-module dependency cleanup

### Full plugin capability expansion (SDK v5)

- User plugin APIs
- Declarative UI
- Server WASM host APIs
- Example

### Server-side WASM plugins and AI proxy

- WASM server runtime (migration 0036)
- Host capabilities
- Server-side AI proxy
- Examples and docs

### Two-layer plugin system

- Full pages for user plugins (SDK v3)
- Account-level server data
- Admin server plugins
- Examples and docs
- Integration fixes

### Plugin capabilities (SDK v2)

- More host APIs
- Declarative UI expansion
- Example and docs

### Security & deployment hardening

- Password-reset tokens stored hashed (migration 0034)
- No weak DB_DSN default
- Log redaction
- HTTPS and security headers
- Production log risk blocked
- No internal error leakage

### Performance (3 Mbps target)

- Smaller first-load payload for the web app
- Smarter Service Worker caching
- Precompressed artifacts

### Settings UX improvements

- Information architecture
- Controls and status
- Content details
- Visual and accessibility polish
- Settings follow-up fixes
- No more duplicate sessions per re-login
- Server version injection
- Admin console visual redesign

Full record: [docs/changelog/en/0.14.0.md](docs/changelog/en/0.14.0.md)

## [0.12.0] - 2026-11-23

### Changed

- Explicit Gatekeeper policy
- Images converted to WebP server-side
- Media streaming optimisation (streaming / lazy / layered / on-demand / prefetch)
- Frontend performance pass (images / chunking / render path / long tasks)
- Business rules back into the service core (batch 1)
- Cross-platform visual consistency (batch 1)
- Cohesion/coupling cleanup (batch 1)
- Security hardening: single-device revocation now actually works
- …and 1 more in the full record

### Added

- Desktop chat capability landed
- Unified sign-in centre (OAuth Provider) ready
- QR sign-in closed loop across desktop and mobile
- Multi-client integration (desktop / mobile / SSO / Hub)
- JWT now carries a `sid` session ID
- Object storage provider presets + connection self-test
- Multi-channel email (SMTP + HTTP API)

Full record: [docs/changelog/en/0.12.0.md](docs/changelog/en/0.12.0.md)

## [0.11.1] - 2026-11-23

### Performance

- List avatars switch to 64×64 thumbnails (round five)
- Auth read amplification and broadcast-audience scan fixes (round four)
- Hot-path query and render cost cuts (round three)

### Added

- Automatic updates (upgrade when a new Release tag appears)

Full record: [docs/changelog/en/0.11.1.md](docs/changelog/en/0.11.1.md)

## [0.11.0] - 2026-11-23

### Changed

- Performance deep cuts: member cache / async logging / message-row componentization / store indexing / in-house feedback components
- Performance: hot-path optimization for WS and lists (fewer DB round-trips server-side, render hotspots removed client-side)
- Plugin kernel trust-chain hardening (upgrade re-confirmation / install audit / event permission table)
- Install / update source is now GitHub only
- Images are now stored once

### Added

- Merged forwarding upgraded to chat-record cards
- Two-factor authentication 2FA (off by default; opt-in / opt-out anytime)
- QR sign-in (desktop ↔ phone)
- API reference (integrator's manual)
- CI workflow
- Frontend layering landed (core/network unified network layer + features module skeleton + token audit gate)
- Plugin sandbox media capability (generic kernel base, no business semantics)
- Unified login (aggregated login center SSO)
- …and 2 more in the full record

### Fixed

- Plugin top-level variables clobbered the host-injected SDK
- Declarative UI required `props`, rejecting purely structural panels
- Compatibility for existing users and logout cleanup after `/uploads` switched to cookie auth
- Friend relationships / email verification codes lacked unique constraints (minor)
- Audit logs truncated by bytes (minor)
- Web Push unsubscribe allowed privilege escalation (minor)
- Catch-up messages after reconnect lacked reply summaries (minor)
- HTTP server lacked timeouts (minor)
- …and 41 more in the full record

### Docs

- Rewrote `docs/architecture/设计文档.md` (feature scope / directory / tables / complete REST and WS frames), `docs/backend/后端需求规格.md`, `docs/frontend/前端技术方案.md`, `docs/ops/运维手册.md`, `web/README.md` and `server/README.md` against the current code; fixed references to the deleted `update.ps1` / `coverage.ps1` and malformed entries in the CHANGELOG.
- Added [`docs/backend/安全与迁移指南.md`](docs/backend/安全与迁移指南.md): turns this round of fixes into a handover document — `/uploads` auth and cookie lifecycle, logout and `token_version`, WS all-frame revalidation and the token log risk, plugin sandbox/CSP/permissions and **bare `fetch` no longer working**, upload sniffing and GC rules, rollout/rollback for migrations `0023`–`0025`, Docker version and image-source args. README, design doc, backend spec, ops manual, plugin development and frontend guide now include it in their indexes and correct outdated statements (long-term public caching of `/uploads`, silent SMTP downgrade, `logout-others` only re-checking without kicking, "check-then-insert is acceptable" for direct chats, etc.).

Full record: [docs/changelog/en/0.11.0.md](docs/changelog/en/0.11.0.md)

## [0.10.3] - 2026-11-06

### Added

- Release-based install and update (no compiling on the server)
- Graphical updates in the admin console (online update tab)
- Install/uninstall system improvements
- Hot update (zero-downtime upgrade)
- One-command install script (BT Panel style)
- Transparent install-script passwords
- Local cache management in settings
- Message-flow reading aids
- …and 1 more in the full record

### Fixed

- Completed `server/.env.example`
- Release package binaries had no executable bit (203/EXEC)
- Port prompts were always skipped, breaking deployment
- sha256 verification defeated by Gitee's anti-hotlink page
- install.sh failed to create the database after auto-installing MySQL (ERROR 1698)
- install.sh skip hints and the --force argument
- install.sh aborted on an undefined variable
- Notification drawer copy failed to compile

### Performance

- Image message thumbnails
- Message search FULLTEXT

Full record: [docs/changelog/en/0.10.3.md](docs/changelog/en/0.10.3.md)

## [0.10.2] - 2026-11-06

### Performance

- Uploads no longer load the whole file into memory
- Local storage quota cache

Full record: [docs/changelog/en/0.10.2.md](docs/changelog/en/0.10.2.md)

## [0.10.1] - 2026-11-06

### Fixed

- Send failures could only be seen, not retried
- No hint when disconnected
- Detail drawer too wide on mobile
- Video bubbles too small on mobile

### Changed

- The forward and report overlays support **closing with `Esc`** and move focus into the panel when opened (keyboard users used to be trapped in the overlay)
- `web/package.json` version aligned to `0.10.1` (not shown in the UI; it only avoids confusion with git tags)

Full record: [docs/changelog/en/0.10.1.md](docs/changelog/en/0.10.1.md)

## [0.10.0] - 2026-11-06

### Added

- Video messages
- Email verification at registration
- Email rebinding requires verification
- Message content search
- TypeScript support for plugins and more extension points
- Media messages
- Stickers
- IM experience enhancements
- …and 17 more in the full record

### Changed

- Emoji reactions not yet enabled
- Recall notices disappear automatically after 3 minutes
- Information architecture reorganized
- Empty-conversation placeholder uses the product favicon

### Fixed

- Conversation detail drawer was unclickable
- Recall consistency
- Forwarding and merged forwarding
- Message reliability
- Auth flows
- Admin settings
- Groups and members
- Message list and search
- …and 1 more in the full record

### Performance

- Conversation list reads an order of magnitude fewer rows
- `/api/site` no longer does a full-table `COUNT`
- Added the `messages.sender_id` index
- Frontend

### Security

- Request body size limit
- Security response headers
- Reset links no longer logged by default
- nginx access log disabled for `/ws`

Full record: [docs/changelog/en/0.10.0.md](docs/changelog/en/0.10.0.md)

## [0.9.0] - 2026-10-25

### Added

- User custom avatars
- Profile card
- Feishu-style four-column layout
- Selectable login-page background
- Unified settings page
- Coverage tooling

### Fixed

- `text/plain` and similar uploads were always rejected
- Duplicate migration version numbers
- Same friend appearing twice
- Favorites opened to a blank screen
- Message timestamp row was clipped
- UnoCSS opacity modifiers didn't work on CSS variables
- Had admin permission but couldn't enter the admin console
- Detail panel "Leave group" button was squashed into a thin line
- …and 10 more in the full record

### Performance

- TDesign switched to on-demand imports (removed `app.use(TDesign)` global registration), components chunked with their routes: **first-load gzip 262 kB → 104 kB**
- `vite-plugin-vue-devtools` only enabled in development

Full record: [docs/changelog/en/0.9.0.md](docs/changelog/en/0.9.0.md)

## [0.8.0] - 2026-10-24

### Added

- Unified motion system: route / conversation transitions, message entrance & micro-interactions
- Chat UI polish and an "Add friend" dialog (four entry points: conversation list, new menu, empty state, profile area)
- "Add friend / accept request" actions in the direct-chat profile panel
- Conversation list filters (all / unread / direct / group)
- Avatar / nickname changes broadcast via WebSocket to conversation, friend & group member lists

Full record: [docs/changelog/en/0.8.0.md](docs/changelog/en/0.8.0.md)

## [0.7.0] - 2026-10-24

### Added

- Immersive login page: background scene component `AuthScene` (custom background images), centered card, register switched to a link toggle
- Redesigned password recovery page: same scene, two-step progress indicator, keeps the filled email
- Terms agreement checkbox: checked by default on login, actively required on register, state remembered locally
- Favicon and mobile `theme-color` (follows light/dark theme)

### Changed

- De-developmentalized UI copy: register subtitle, recovery hints, email notes, admin version note reworded for end users; internal rules centralized in the README
- Terms / Privacy entry points kept only on the login / register pages

Full record: [docs/changelog/en/0.7.0.md](docs/changelog/en/0.7.0.md)

## [0.6.0] - 2026-10-24

### Fixed

- Unread count could go negative on recall
- Inconsistent permission checks after owner transfer
- Duplicate group join returned 500
- Login / register rate-limit bypass (tightened trusted proxy ranges)
- GORM logs printing SQL parameters in plaintext

### Added

- Unified motion & theme token system (`--mc-*`)
- Declarative rendering whitelist for plugin panels

Full record: [docs/changelog/en/0.6.0.md](docs/changelog/en/0.6.0.md)
