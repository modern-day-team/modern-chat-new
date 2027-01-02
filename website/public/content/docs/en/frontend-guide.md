# ModernChat Frontend Guide (web/)

> For people **changing the frontend**: structure, state, realtime pipeline, performance conventions and the easy-to-hit pitfalls.
> API contracts: [后端需求规格.md](后端需求规格.md); product & architecture trade-offs: [设计文档.md](设计文档.md).

---

## 1. Scope & Stack

The frontend is a Vue 3 SPA that **does not depend on any server rendering**: all data comes from REST (`/api/*`) and one long-lived connection (`/ws`).

| Layer | Choice | Version |
|---|---|---|
| Framework | Vue 3 (`<script setup>` + Composition API) | ^3.5.42 |
| Build | Vite | ^8.2.2 |
| Language | TypeScript | ~6.0.0 |
| State | Pinia | ^4.0.3 |
| Router | Vue Router | ^5.3.1 |
| i18n | vue-i18n | ^11.4.16 |
| Styles | **UnoCSS** | ^66 (atomic classes; colors map to the `--td-*` / `--mc-*` variables) |
| Components | **`components/ui/Ui*` (in-house)** | 18 `Ui*` controls cover the whole UI (including `UiFormField`, `UiTable`, `UiPagination`); **no third-party component library**: TDesign (2026-12-19) and Naive UI (2026-12-27) both removed |
| Icons | local `components/ui/icons.ts` | in-project inline SVG icon set (39 icons, no external dependency) |
| Long lists | vue-virtual-scroller | ^3.0.5 |


Design principle: **keep the kernel thin**. Accounts / friends / conversations / text + image + audio + video messages / the plugin runtime belong to the kernel; emoji reactions, Markdown, theme skins, bots and similar enhancements come from plugins. The frontend provides **22** whitelist declarative components for plugin rendering (`text / image / button / input / select / textarea / checkbox / switch / segmented / card / list / divider / link / table / progress / badge / tabs / steps / empty / loading / upload / markdown`; the list matches `ALLOWED_COMPONENTS` in `web/src/composables/plugin/uiDesc.ts`).

---

## 2. Directory Structure

```
web/src/
├── main.ts                 # App assembly: pinia / i18n / router, dependency injection (upload deps / http client identity); no component-library plugin registration (see §7)
├── App.vue                 # Root: RouterView + global styles + unread badge
├── core/                   # kernel: transport primitives; sync-importable, no business logic, no third-party crypto or browser-only APIs
│   ├── network/            # single outbound network layer (business only goes through it)
│   │   ├── http.ts         # fetch wrapper: Bearer injection, error normalization, 401 clears token; honors caller AbortSignal
│   │   ├── ws.ts           # WebSocket transport kernel: connect/heartbeat/full-jitter backoff/connect timeout/online fast recovery/handshake stats
│   │   ├── uuid.ts         # UUID v4 (falls back to getRandomValues / Math.random outside secure contexts)
│   │   └── safeRedirect.ts # in-site redirect whitelist
│   └── message/            # envelope (enc1./enc2. detection) + agentEnvelope (on-device Agent JSON codec)
├── api/                    # API layer: backend use cases, may only depend on core/ and types/ (app abilities go through injection)
│   ├── {auth,user,chat,agent,plugin,admin,site}.ts  # REST use cases split by domain
│   ├── upload/             # upload orchestration: task (card/slot gate) / xhr / retry / presign / env / deps
│   │                       #   / tracked (main flow + uploadForm entry); timeouts / cancellation / unified rawFetch
│   ├── types.ts            # shared API types
│   ├── paths.ts            # path building (encodeURIComponent semantics)
│   └── index.ts            # barrel: business code imports from '@/api' (upload from '@/api/upload')
├── lib/                    # client infrastructure & dependency-inversion interfaces (core/ and api/ must not import it)
│   ├── clientIdentity.ts   # client identity: UA parsing / device ID / version (injected into http headers by main.ts; shared with the WS handshake)
│   ├── notice.ts           # narrow toast interface (used by stores / composables; main.ts registers the MessagePlugin implementation)
│   ├── messageRules.ts     # pure message rule helpers (recall window / @-mention detection / media type check)
│   └── storage/            # local cache primitives (formerly core/storage)
│       ├── idb.ts          # IndexedDB opener shared by message/upload/poster caches (keys stay isolated)
│       └── boundedCache.ts # bounded localStorage JSON cache (voice duration/waveform; parsed mirror)
├── optional/               # optional layer: dynamic import() only, never in the main bundle
│   ├── e2ee/               # X25519 identity, conversation key wrapping, AES-GCM envelope (noble split out); bytes.ts zero-dependency byte helpers
│   └── agent/              # ondevice/ (built-in browser model adapter) + preset.ts (market deep link)
├── features/               # business modules (each has README boundary rules: chat / contacts / settings)
├── stores/                 # Pinia (see §3): auth / ws / conversations (+ conversations/{indexing,drafts,members}) / messageCache /
│                           # friends / favorites / e2ee / agents / badge / plugins / layout / site / prefs /
│                           # callLauncher (call start orchestration) / groupCall (group voice state) / videoAutoLoad
├── composables/
│   ├── useWebSocket.ts     # connect on mount, disconnect on unmount, bind uplink outlets
│   ├── plugin/             # uiDesc (desc validation) / permissions / sandbox (CSP & boot HTML)
│   ├── pluginHostLazy.ts   # do not download the host chunk when no plugin is enabled
│   ├── usePluginHost.ts    # plugin host orchestration: iframe sandbox lifecycle, postMessage protocol, event bus
│   ├── notifications.ts    # desktop notifications / Web Push toggle & delivery
│   ├── announcement.ts     # local read position of the site-wide announcement
│   ├── localCache.ts / uploadCache.ts / useUploadCacheUrl.ts
│   ├── videoPoster.ts / videoPosterCache.ts / videoPreview.ts / videoMetaQueue.ts
│   ├── videoMemoryGuard.ts / singleVideoPlayback.ts / useCallWindowTarget.ts / useFloatingWindow.ts
│   ├── format.ts / clipboard.ts / download.ts / useMediaQuery.ts
│   ├── useOverlay.ts       # overlay focus trap / body scroll lock / layer stack
│   └── useAppI18n.ts       # t / te (error message mapping)
├── components/
│   ├── chat/               # AppRail / GroupPane / ConvSidebar / ConversationRow / MessagePane / MessageRow /
│   │                       # MessageComposer / DetailPanel / PluginDrawer (+ pluginDeps / pluginSettings pure logic) / FavoriteDrawer / NotificationDrawer /
│   │                       # AnnouncementDialog / VoiceMessage / VideoPlayer (+ VideoThumb) / MergeForwardCard / ProfileCard /
│   │                       # AddFriendDialog / UploadProgressStack / E2EEPanel / AgentManagerDialog / AgentApprovalDialog
│   ├── common/             # AuthScene / AvatarBadge / QuickPrefs / AppBackgroundPicker / PaneResizer /
│   │                       # ContextMenu / ImageLightbox / VideoLightbox
│   ├── call/               # CallOverlay / GroupCallOverlay (1:1 + group calls) / logic.ts / quality.ts (tiers & adaptation) / sfu.ts (SFU connection)
│   ├── admin/              # OwnerTransferPanel
│   ├── ui/                 # 18 in-house Ui* controls (incl. UiFormField / UiTable / UiPagination) + SettingsRow / SettingsSegmented + icons
│   └── declarative/        # declarative UI renderer (22 whitelist components incl. markdown parser) + plugin panels
├── views/                  # auth (Auth/Forgot/QrConfirm/SsoCallback/Maintenance) / chat (ChatLayout/Join/
│                           # PluginPage/ServerPluginPage) / settings / legal / admin (incl. AdminCallPanel)
├── router/index.ts         # routes + auth & site-admin guards
├── i18n/                   # zh-CN.ts / en-US.ts / errors.ts (Chinese server errors → English)
├── content/legal.ts        # Terms / Privacy texts
├── types/proto.ts          # WS frame & entity type contracts (shared with backend)
└── assets/                 # tokens.css (project-owned --td-* tokens) + main.css (--mc-* tokens/utilities/motion) + grid.css
```

### 2.1 Layering & module boundaries (high cohesion, low coupling)

```
views / features/*        business layer: only calls stores and api use cases; never builds URLs or bare-fetches
stores / composables      state & composition layer: state machines, side-effect orchestration; cross-module abilities exposed via stores
api/                      API layer: typed REST use-case registry; only depends on core/ and types/, app abilities go through injection
core/                     kernel: sync-importable, no business logic, no third-party crypto libs and no browser-only APIs
optional/                 optional layer: dynamic import() only, downloaded on demand
components/ui             shared widget layer: tokenized styles
components/declarative    plugin declarative-UI renderer (kernel)
```

**Kernel / API / optional-layer split (`core/` → `api/` → `optional/`)**

The kernel must stay thin — the dividing line is "is this a transport primitive": the REST use-case registry (formerly `core/network/endpoints`) is a business use-case list and belongs to the `api/` layer; the kernel keeps only transport capabilities such as `http/rawFetch/ws`.

| Criterion | Home |
|---|---|
| Must be judged synchronously while rendering (cipher prefix, Agent envelope JSON) | `core/` |
| Transport primitives (http / rawFetch / ws), error normalization | `core/` |
| REST use-case registry (typed API client) | `api/` |
| Local cache primitives (idb / boundedCache) | `lib/storage/` |
| Client identity (UA parsing / device ID / version) | `lib/clientIdentity.ts` (injected into http via `configureHttpDeps` from `main.ts`) |
| Zero-dependency byte helpers (base64url / UTF-8, used by E2EE only) | `optional/e2ee/` |
| Third-party crypto (noble curves), Web Crypto encryption | `optional/e2ee/` |
| Browser-only APIs (`window.ai` / `LanguageModel`) | `optional/agent/` |

Rules and gate:

- **`core/` may only statically depend on `core/`, `types/` and third-party packages**: it must not statically import `optional/`, `api/` or any app layer (`stores/` / `composables/` / `i18n/` / `components/` / `views/` / `features/` / `router/` / `lib/`). `import type` and dynamic `import()` are allowed; test files are exempt.
- **`api/` may only statically depend on `api/`, `core/`, `types/` and third-party packages**: it must not statically import `optional/` or app layers; app capabilities go through injection — the upload layer injects the site relay-fallback switch, messages and `cacheUploadedBlob` through `configureUploadDeps()` in `api/upload/deps.ts` (wired in `main.ts`, with conservative defaults when not injected) and no longer imports `@/stores/site` / `@/i18n`.
- **`lib/` may only statically depend on `lib/`, `core/`, `types/` and third-party packages**: shared infrastructure must not depend on stores / components; UI or runtime capabilities go through registration / injection (e.g. `setNoticeHandler` in `lib/notice.ts` is wired by `main.ts`).
- **App-layer reverse dependencies are also gated**: `stores/` and `composables/` must not statically import `components/` / `views/` / `router/` / `features/`; `components/` must not statically import `views/` / `router/` / `features/`. Stores that need a toast use the narrow `lib/notice` interface (`main.ts` registers `MessagePlugin`), and pure rules live in `lib/` (e.g. `lib/messageRules.ts`) instead of importing `@/components/ui/feedback` or logic inside component folders.
- `optional/` may statically depend on `core/` (the direction only ever points inward); apart from registered exceptions, other directories must not statically import `optional/`.
- Gate: `node scripts/check-layers.mjs`, wired into the frontend CI job, enforces the layering above through `LAYER_RULES` (allowlists for core / api / lib, reverse constraints for stores / composables / components). `core/` and `api/` have no exemption path; `stores/` static-optional exceptions are registered in the script's `ALLOW` table with a reason (currently only `stores/e2ee.ts` — the conversation keyring needs the synchronous AES-GCM envelope helpers and byte utilities, and making those dynamic would force every e2ee store read/write to become async).
- Result today: the noble curves ship as their own chunk (`ed25519-*.js`) and the on-device Agent implementation as another (`agent-*.js`); neither appears in the main entry's chunk list.

- **Single network outlet**: REST goes through `http()` in `core/network/http` (Bearer injection, error normalization, 401 clears token); non-JSON responses go through `rawFetch()` in the same file (same auth / timeout / 401 / cancellation semantics). A caller-supplied `AbortSignal` is forwarded to the underlying request: a pre-aborted signal sends nothing, an in-flight abort throws `AbortError` as-is (not normalized into a timeout `ApiError`). Concurrent 401s go through a single-flight handler: one failed session clears login state, invokes the callback and redirects only once, reset when a new token is written. Client identity headers (`X-Client-Platform` / `Type` / `Version` / `Device-ID`) are no longer parsed by the kernel: `lib/clientIdentity.ts` does the UA parsing / device ID / version, and `main.ts` injects them at startup via `configureHttpDeps()` (no such headers when not injected); `CLIENT_IDENTITY` is also used by `stores/ws.ts` to build the WS handshake query. Every endpoint is registered in the `api/` layer registry (the `@/api` barrel; types in `api/types.ts`, path building in `api/paths.ts`); the WS transport (connect / heartbeat / exponential-backoff reconnect / handshake-failure stats) lives in `WsChannel` in `core/network/ws`, business-free. The business WS state machine (online set, offline banner, kicked sign-out, session probe) stays in `stores/ws.ts` and drives the channel through callbacks — dependencies always point `business → core`.
- **Local cache primitives**: `lib/storage/idb.ts` (IndexedDB opener) and `lib/storage/boundedCache.ts` (bounded localStorage cache shared by voice duration / waveform) provide storage primitives only and carry no business keys; business code must not re-implement open / fallback or eviction logic. They are app-layer shared infrastructure (not in the `core/` / `api/` allowlist) and must not be imported by `core/` or `api/`.
- **Business modules don't invade each other**: `features/{chat,contacts,settings}` each carry a README (ownership list + boundary rules + known coupling). Modules may reach each other only through shared layers (stores / core/ / api/ / components/ui); navigation between modules uses the router and events, never direct mutation of another module's component state. New files land directly in `features/<module>/`; existing files migrate per the README lists. Known coupling (ConvSidebar carries both conversations and contacts; DetailPanel inlines friend actions) is listed in each README — isolation requires designing the inter-module interfaces before moving files.
- **Design tokens centralized**: the source of truth is `assets/tokens.css` (project-owned `--td-*`) + `assets/main.css` (`--mc-*`); pages must not scatter hardcoded colors. Gate: `web/scripts/audit-tokens.mjs` (reports only, never rewrites), exempting `var(--token, fallback)` and domain-data colors in JS (avatar palette / color picker). Current baseline is 32 findings: the AuthScene decorative art (a fixed visual) and dark scrims (always-black by design) are intentional; the rest (e.g. AvatarBadge `#e4efff`) map to tokens during visual refactoring.

---

## 3. State Management (Pinia)

| store | Responsibility | Key points |
|---|---|---|
| `auth` | token, current user, isAdmin | token stored at `localStorage.mc_token`, read/written by `core/network/http.ts`; `/uploads/**` requires login and is served with `Cache-Control: private, max-age=3600`; logout also calls `POST /api/auth/logout` to clear the same-origin `mc_auth` cookie (clearing localStorage alone would leave `/uploads` directly openable in the same browser for 7 days after logout) |
| `ws` | connection state, online set, frames | `send()` returns a **boolean**: when the connection is unavailable the caller must mark the message failed, never silently drop it |
| `conversations` | conversation list, per-conversation message cache, unread, send queue | optimistic messages + `clientMsgId` idempotency; `resync()` fills data after reconnects |
| `friends` | friends, incoming requests, request count | decoupled from `conversations`; friend changes push separately |
| `favorites` | favorite id set (drives the right-click "favorite / unfavorite" entry) | fetch 200 ids at once, decide locally |
| `e2ee` | identity key, conversation keyring, encrypt/decrypt and E2EE toggle | the identity private key lives in memory only after unlock; the persistent copy is a passphrase-encrypted blob in `indexedDB: modernchat-e2ee/identity` (scoped per account as `u:<userId>`); conversation CKs live in memory only and are never written to localStorage (legacy plaintext keys are cleared on logout); `e2ee_state` frames and `/api/site`'s `e2eeEnabled` keep the toggle in sync |
| `agents` | Agent REST, conversation bindings and audit cache | decoupled from `conversations`: AgentBrief cache and manager dialog state live here, streaming runs and messages stay in `conversations` |
| `badge` | tab unread badge count | lightweight store; `App.vue` does not statically import `conversations`, the unread total is owned by `badge` |
| `plugins` | plugin list (enable / disable / global takedown) | works with the plugin host `usePluginHost` |
| `layout` | widths, docked / drawer, expanded state of the group pane / conversation list / detail panel | `localStorage.mc_layout`, persisted across reloads |
| `site` | `GET /api/site` public config | 30s polling, paused while the page is hidden, shallow compare to avoid full-screen re-renders |
| `prefs` | language, theme, auth-page background color & effects, site-wide page background color & texture | writes `localStorage` only, never affects others |

**Data flow**

```
view ──calls──▶ store ──HTTP──▶ api/*  ──▶ backend
  ▲                              │
  └──── WS frames ──▶ ws store ──┘
```

- Reads go through REST, writes through store actions; views never `fetch` directly
- Downlink WS frames dispatch in `ws.ts`: `message` / `message_update` / `recall` / `reaction` / `message_delivered` / `message_admin_deleted` / `read` / `typing` / `presence` / `user_change` / `conv_change` / `e2ee_state` / `agent_start` / `agent_delta` / `agent_end` / `agent_tool_call` / `agent_approval` / `agent_error` / `kicked` / `error`; `call.*` call signaling is dispatched on the side in `onFrame()`
- **`user_change` is consumed directly by `ws.ts`**: it updates both `conversations` (direct-chat peers + group member caches) and `friends` (friends / requests), while the user's other devices also update `auth.user`; otherwise nickname/avatar changes would require a page refresh even though the server broadcasts the frame
- **`conv_change` is incremental only**: a plain frame (just a new message) no longer refetches `/api/conversations` — the `message` frame has already updated the last message / unread count locally; only a `meta` frame (member / group name / announcement changes) or a conversation **not yet present locally** triggers a refetch. The old behaviour fired a full list request plus a whole-array reference swap for every message from someone else (re-rendering the list, group pane and chat page)

---

## 4. Realtime Pipeline (WebSocket)

`composables/useWebSocket.ts` owns the component mount lifecycle (connect on mount / disconnect on unmount / bind uplink outlets), `WsChannel` in `core/network/ws.ts` owns the transport (connect, heartbeat, reconnect, handshake-failure stats), and `stores/ws.ts` owns business state and frame dispatch.

- **Heartbeat**: client ping every 25s; no pong within 8s marks the connection dead and forces a close. When the page returns to the foreground it immediately sends a ping and resets the timeout (background-tab timers are throttled and would otherwise kill a healthy connection)
- **Handshake timeout**: a connection stuck in `CONNECTING` for more than 10s is closed proactively and enters reconnect (a proxy silently dropping packets can no longer leave the channel stuck forever)
- **Reconnect**: exponential backoff (from 1s, cap 30s) + full jitter (random wait in `[0, delay]`, preventing a thundering herd when clients reconnect together after a restart or network recovery); `closedByUser` distinguishes "intentional" (logout) from "unexpected"; a handshake-failure threshold callback that calls `disconnect()` synchronously no longer schedules a reconnect, and both `scheduleReconnect` entry and its timer callback check `closedByUser`
- **Fast recovery**: on the `online` event and when returning to the foreground, a disconnected channel **reconnects immediately** (skipping the remaining backoff timer), while an open channel sends a probe ping. `visibilitychange` / `online` listeners are attached in `connect()` and removed on an explicit `disconnect()` — they stay attached through the automatic reconnect cycle, otherwise network-recovery events would be missed
- **Must resync after reconnect**: the server doesn't replay frames missed while offline, so `onopen` calls `conversations.resync()` on non-first connections → re-pull the conversation list + latest messages of the open conversation (merged & deduped by `clientMsgId`)
- **Clear the online set on disconnect**: otherwise stale "online" dots linger
- **Failed sends must be visible**: `ws.send()` returns `false` when the connection isn't ready; `conversations.sendText()` immediately marks the optimistic message `failed` so the user can retry (never stuck at "sending")
- **Every uplink frame is revalidated on the server**: a ban / invalidated `token_version` makes any uplink frame (even `ping`) return `error` and disconnect. The client must treat a `kicked` frame and "auth-type disconnects" as **requiring a fresh login**, not just as an ordinary dropout to retry with exponential backoff — otherwise it loops forever between "reconnected" and "kicked again"
- **Handshake auth**: the JWT is no longer put in the query string (tokens would linger in proxy / access logs and browser history). WS handshakes rely on the HttpOnly `mc_auth` cookie set by login and authenticated requests, sent automatically on same-origin handshakes; the server still accepts `?token=` for external clients

Uplink frames: `chat` / `read` / `delivered` / `recall` / `edit` / `reaction` / `typing` / `ping`, plus `call.*` / `call.group.*` (1:1 and group call signaling, media switching, connection-detail reporting) and `agent.invoke` / `agent.cancel` / `agent.approve` (backend spec §3.3).
- **Direct chat delivery**: after receiving a direct chat message the client automatically sends `delivered`; the sender renders "Delivered" from it
- **Emoji reactions**: `toggleReaction()` sends `reaction`; locally the `{emoji,count,mine}` triple is maintained incrementally from broadcasts
- A single uplink frame is capped at 64 KB (server `maxMsgSize`), so the frontend needs no extra truncation; the input area still pre-validates against `site.maxMessageLength`

### 4.1 Realtime calls (WebRTC + TURN / SFU)

- **Signaling over WS, media never through the main server**: `call.*` / `call.group.*` frames are dispatched through `stores/ws.ts`'s `onFrame()` side channel (never the message state machine). Components live in `components/call/`: `CallOverlay.vue` (1:1), `GroupCallOverlay.vue` (group voice), `logic.ts` (state machine & route derivation), `quality.ts` (quality tiers & auto adaptation), `sfu.ts` (SFU WebSocket: receives the SFU offer, answers, forwards ICE); orchestration and group state live in `stores/callLauncher.ts` / `stores/groupCall.ts`; call-record rendering and `callRecordCounterpartId()` live in `MessageRow.vue` / `lib/messageRules.ts`.
- **One-to-one state machine**: `idle → incoming (60s ring) → connecting (30s fallback) → active → ended`. `callId` comes from `crypto.randomUUID()`; **clients never send `toSid`** — the server derives the target device from `callId` + sender identity. A failed key-frame send rolls back local state; a peer disconnect arrives as `call.ended{reason:"disconnect"}`.
- **Media & config**: `RTCPeerConnection` + `getUserMedia`; ICE / SFU config comes from authenticated `GET /api/call/config` (`iceServers`, `forceRelay`, `forceRelayUnavailable`, `forceRelayReason`, `sfuUrl`); `/api/site` `call:{enabled,configured}` only drives entry visibility and `mediaDomains` allows external media domains. When forced relay has no TURN the client silently retries (up to 4 times, 5s budget), falls back to SFU when configured (voice too), otherwise shows the reason and ends the call (never falls back to P2P).
- **SFU & diagnostics**: video with `sfuUrl` (or forced-relay fallback) uses `sfu.ts` with the server-issued `call.sfu{callId, token}`; failures retry up to 10 times (10s each), progress is shown in the call status bar, and final `call.diag` exchange decides which side is responsible.
- **Group voice calls (mesh)**: `GroupCallOverlay` + `stores/groupCall.ts`; members join via `call.group.join`, receive `call.group.state` snapshots, build pairwise peer connections (lower userId sends the offer), switch everyone to relay on failure via `call.group.relay`, invite members with `call.group.invite`; a single participant closes after 60s.
- **Switching & screen share**: `call.switch` toggles voice ↔ video (both quotas checked, new SFU token / TURN prepared); `call.video-state` / `call.peer-state` sync camera / screen-share state (both off >60s auto voice, either on auto video). Screen sharing uses `getDisplayMedia` + `replaceTrack`.
- **Quality tiers (`quality.ts`)**: 360P (640×360@24fps, 800 kbps cap, default) / 720P (1280×720@30fps, 1.5 Mbps) / 1080P (1920×1080@30fps, 3 Mbps, admin/owner only; others fall back to 720P). Applies to capture constraints and sender bitrate caps (prefer `maintain-framerate`), works for P2P and SFU without renegotiation. Auto mode samples `getStats()` every 4s (outgoing bitrate / RTT / packet loss / `qualityLimitationReason`), upgrades after two consecutive passes, downgrades immediately on constraint/loss ≥10%/high RTT with a 20s cooldown; camera tracks set `contentHint='motion'` (screen share excluded). Choice persisted locally; hidden for voice calls.
- **Call window & lifecycle**: settings preference in-page / standalone (Document Picture-in-Picture, falling back to in-page); floating window drag / resize (min 340×150 voice, 350×280 video), clamped to viewport and persisted, rAF-coalesced updates. Hang-up / reject / timeout / error all run one `cleanup()` (stops `MediaStream` and closes `pc`), also on unmount and WS disconnect; local preview self-heals via `ensureLocalPreviewPlaying()` and each 1s heartbeat also resumes a paused remote `<video>`; the global single-video-playback guard skips call videos marked `data-call-video`.
- **Quota & reporting**: reads `GET /api/call/quota`; voice reminders at 30 / 10 minutes, video 30-minute notice plus a persistent countdown every 15s from 10 minutes, auto-end at zero; `call.usage` every 15s and `POST /api/call/usage` as needed; server settlement subtracts reported seconds.
- **Connection details**: every 3s reads the selected candidate pair from `getStats()` and reports `call.transport` (protocol / port / candidate type / relay kind); the call status bar derives the route (direct / P2P / server relay), group calls take the worst one.
- **Call records**: ended calls appear as `msgType=call` messages (`{peerId, mediaType, seconds, callerName}`); the card shows outgoing / incoming + counterpart + duration, only the caller side can tap to call again; a missing `callerName` resolves via the message `senderId` (never `peerId`).
- **Visual**: incoming dialog and floating window use only `--mc-*` / `--td-*` tokens and in-house `Ui*` controls; motion uses token durations/easings with reduced-motion support; the `call` i18n group is mirrored in zh/en.

---

## 5. Routes & Guards

| Route | Access | Notes |
|---|---|---|
| `/login` `/register` | public | logged-in visitors bounce to the chat page |
| `/forgot` | public | two steps: email → token + new password. When the emailed link carries `?token=`, the page **jumps straight to step two and fills in the token**, then strips the token from the address bar (so screenshots/shares can't leak it); the email body also contains the raw token so it can still be pasted by hand if a gateway rewrites the link |
| `/terms` `/privacy` | public | legal texts, entry only from the login page (must be directly reachable) |
| `/settings` | public | appearance without login; the account area requires login |
| `/chat` | auth required | main UI |
| `/admin` | site admin required | admin console |

Guards live in `router/index.ts`: on refresh, `auth.fetchMe()` runs first to learn the role before allowing `/admin` (**never trusts the role stored in localStorage**, so a role change can't leave a stale frontend in the console).

---

## 6. i18n, Theme & Preferences

**i18n**: `i18n/index.ts` defaults to the browser language (`zh*` → Chinese, otherwise English), persisted at `localStorage.mc_lang`. New copy must add keys to **both** `zh-CN.ts` and `en-US.ts`. Chinese server errors are mapped to English by `i18n/errors.ts`; unmapped ones pass through unchanged.

**Theme**: `stores/prefs.ts` drives project-owned `--td-*` tokens (`assets/tokens.css`) via `:root[theme-mode="dark"|"light"]`; every control and page reads the same variables, so switching applies globally; tri-state: system / light / dark. An inline script in `index.html` presets theme & background before styles apply, **avoiding first-paint white/blue flashes**.

**Color rules**: always tokens, never hardcoded colors.

- `--td-*`: project-owned design tokens (`assets/tokens.css`; prefix kept for existing styles and the plugin `ui:theme` contract that only allows `--td-*`)
- `--mc-text-faint` / `--mc-link` / `--mc-selection` / `--mc-hairline` / `--mc-dur-*` / `--mc-ease-*` / `--mc-scene-color` / `--mc-app-bg` / `--mc-app-pattern`: project auxiliary tokens (see `assets/main.css`)

---

## 7. Performance Conventions

| Topic | Practice | Status |
|---|---|---|
| Component weight | every control is in-house `Ui*` with **no component-library runtime**, imported by name on demand inside SFCs; `VideoPlayer`, `MergeForwardCard` and `ImageLightbox` use `defineAsyncComponent`; the login `qrcode` is dynamically imported when scanning; `usePluginHost` loads through `pluginHostLazy` (no enabled plugins means the host chunk is never downloaded; plugin messages await `whenPluginHost()`); declarative `DeclarativeNodes` is also `defineAsyncComponent` (Ui* controls + markdown parser) | no component-library code at all; `Select`, video, merge-forward, lightbox, QR encoder, plugin host and declarative renderer are all on demand |
| E2EE crypto | `stores/e2ee.ts` statically imports only encoding and message-envelope helpers; the X25519 identity and conversation-key wrapping modules are dynamically `import()`ed on first create/unlock/encrypt/decrypt, so users without E2EE do not download the crypto library | `conversations` chunk gzip **20.86 → 10.46 KB**; the `ed25519` chunk (**9.77 KB gzip**) loads only for E2EE operations |
| Low-frequency chat dialogs | `E2EEPanel`, `AgentManagerDialog`, `AgentApprovalDialog` and `AddFriendDialog` use `defineAsyncComponent` and mount through `v-if` only when visible/opened, so their chunks stay off the chat first screen | chat-route JS gzip **33.14 → 29.25 KB**, CSS gzip **7.96 → 7.23 KB**; E2EE 1.45 KB, Agent manager 2.92 KB, Agent approval 0.97 KB and add-friend 1.65 KB become independent chunks |
| Entry dependencies | `App.vue` no longer statically imports the conversations store: the tab unread badge is fed by `stores/badge`, and the conversations store syncs the total once loaded. Chat and landing entries carry no component-library code | login/landing pages skip the `conversations` chunk (gzip **-17.9 KB**); entry `index` chunk 5.35 KB gzip; the login route also skips the QR encoder (gzip **-8.6 KB**) |
| Plugin host | chat bootstrap only requests the active-plugin list (a small endpoint) and **never downloads** `usePluginHost` (gzip 11.3 KB) when no plugin is enabled; the module is imported on demand when plugins exist, the plugin drawer opens or a plugin page is visited, and plugin messages await `whenPluginHost()`. The "no active plugins" result is cached for 30 seconds so switching conversations or rendering plugin messages does not re-request the list; the drawer force path bypasses it. The plugin message `DeclarativeNodes` is also a `defineAsyncComponent`, loaded only when a plugin message actually renders (Ui* controls + markdown parser, 6.8 KB gzip) | no-plugin/no-plugin-message chats save **11.3 KB + 6.8 KB gzip** on the first chat open; the active list is not re-requested per message; plugin behavior is preserved |
| Polling & boot requests | `/api/site` polls every 30s with `If-None-Match`; a 304 keeps the in-memory config object and its identity. Login/register responses already carry the user, so entering chat no longer re-requests `/api/me`. Plugin-host startup runs in parallel with the list loads, and frame listeners still bind only after the host is ready | chat boot saves 1 RTT; unchanged config costs zero body bytes and no subscriber re-computation |
| Chunking | `manualChunks` pins only the framework core to `vendor`; admin pages are split per route and stay off the first screen | first screen **14 requests / 269.0 KB** (gzip **90.7 KB**, measured 2026-12-14; initial baseline was 133.0 KB gzip); chat route chunk **29.25 KB gzip** (33.14 KB before the E2EE/Agent/add-friend split); login QR encoder **8.6 KB gzip**, plugin host **11.3 KB gzip** and `DeclarativeNodes` **6.8 KB gzip** on demand |
| Transport compression | the build emits `.gz` / `.br`; nginx `gzip_static on` serves the pre-compressed files first | first screen **268.8 KB → 90.4 KB gzip** (-66.3%) |
| Long lists | message stream uses `vue-virtual-scroller`; measured: 2000 history messages render only 21 DOM nodes | in `MessagePane` |
| Message-stream items | `DisplayItemBuilder` reuses date/message items by stable key; a new message only replaces the changed `msg` pointer instead of rebuilding 800+ objects for an 800-message cache, and DynamicScroller no longer treats the whole list as new data | in `MessagePane`; recall, date separators, history trimming and language switching have regressions |
| Conversation sidebar | `lastMessageAt` / pin changes are reordered at the store write point (remove + binary insert) instead of re-sorting the full list in a sidebar computed; each row is a `ConversationRow`, so draft, presence, preview and unread updates touch only that row | 500-row update benchmark **5.17 → 0.083 ms**; 500 conversations × 5000 incremental reorders **226.5 → 76.8 ms** |
| Reconnect backfill | still fetches at most 10 pages serially by cursor, but collects them first and calls `mergeServerPage` once at the end instead of sorting, rebuilding indexes and triggering Vue on every page | 10 pages / 1000 messages × 300 rounds **1207.6 → 184.3 ms (-84.7%)**; ordering, deduplication, `hasMore` and trimming semantics unchanged |
| Images | avatars get `loading="lazy" + decoding="async"` (100 conversations used to fire 100 requests at once); message images **must not** be lazy (conflicts with DynamicScroller measurement, see §8.2) | done |
| Local cache | Derived small data such as voice duration / waveform shares `lib/storage/boundedCache`: the parsed map is cached per `storageKey`, reads only compare the raw localStorage string (writes from other tabs invalidate automatically), writes mutate a shallow copy; `idb.ts` never caches open failures | repeated reads of the same voice clip no longer parse the whole JSON map (up to 200 entries); a failing `setItem` cannot pollute the in-memory mirror |
| Upload progress | Progress events are deduplicated by integer percent: reactive `loaded` / `percent` are not rewritten within the same percent (the initial `loaded=0` is exempt), and late events outside the uploading state are ignored | Upload card re-renders drop to at most once per 1% instead of once per progress event |
| E2EE decrypt | A ciphertext envelope is base64url-decoded once by `parseEnvelope` (the keyId lookup and candidate-key attempts share one nonce / ciphertext view; `envelopeKeyId` decodes only the first 8 chars); candidate key lists are cached per `(convId, keyId)` and invalidated on key changes; key loading happens outside the 16-slot decrypt concurrency gate, and an already-attached legacy CK fallback skips repeating ECDH | long ciphertexts no longer get fully decoded for a 4-byte keyId; key loading on a freshly opened ciphertext-heavy conversation cannot fill the slots and block realtime messages |
| Global listeners | `UiPopup` / `ContextMenu` attach `scroll` / `resize` **only while open**, and `scroll` is `passive`; `WsChannel`'s `visibilitychange` listener is attached/detached with the connection | done |
| Animation | only `transform` / `opacity` (grid effect uses `background-position`), never layout | unified in `main.css` keyframes |
| Accessibility | `prefers-reduced-motion: reduce` stops all decorative animation | auth-page background, message entrances, slider spring, etc. covered |
| devtools | `vite-plugin-vue-devtools` only when `mode === 'development'` | not in production builds |

**Already measured — no need to optimize further** (numbers included so nobody invests twice):

- Backend endpoints take 6–18 ms; they are not the bottleneck;
- After virtual scrolling, the message list scrolls at 60 fps (p95 28.5 ms);
- Opening 2000 history messages has a 115 ms long task; it is pure DOM rendering (27 nodes per message) — optimizing means cutting structure with a high style-regression risk, so it is a **one-off cost and is not done**;
- Adding `content-visibility: auto` to the conversation list makes `scrollHeight` jump from the estimate to the measured value (the scrollbar "jumps once") — **already reverted**;
- The 112 MB heap / 55 MB transfer measured in dev is an artefact of DevTools + uncompressed modules; the production first screen is 269.0 KB (90.7 KB gzip) — **conclusions must be based on `vite preview`**.

> **Ui* conventions**:
> - Form validation pulls in no engine: the caller owns the error strings (`errors` + a `validators` map) and wraps fields in `UiFormField`, which passes `invalid` to the control through a scoped slot (red border); one field is validated on blur, all of them on submit;
> - Admin tables go through `components/ui/UiTable.vue` (native table + `UiPagination`), keeping the `colKey` column shape and named slots — do not hand-write `<table>` in business views;
> - Every control is a named import inside the SFC; **no `app.use` for any component library** (the project has no third-party component library anymore);
> - In-house `UiDrawer` / `UiDialog` / `UiPopup` still use the `visible` prop — write `v-model:visible="xxx"`; a bare `v-model` will not work.

---

## 8. Component & Code Conventions

- Component filenames PascalCase, events kebab-case, props declared explicitly with defaults
- Icons imported **by name** from `@/components/ui/icons` (`import { ChatIcon } from '@/components/ui/icons'`); local inline SVGs with no external icon package. Add new icons in `components/ui/icons.ts` with the same 24×24 stroke style
- **Layout classes belong on the parent container, never passed through a component**: layout properties such as a drawer's `position/z-index/width` must be carried by the **parent component's own element** (e.g. the `div.mc-pane--right` wrapper around `DetailPanel` in `ChatLayout`). Reason: the parent's scoped styles must reach the child's root node, but multi-root children (`DetailPanel` = `.mc-detail` + `ContextMenu` + several `UiDialog`s) **do not receive** the parent's `class` and **fail silently** — once `is-drawer` is lost the drawer has no `z-index` and the full-screen mask covers the whole panel (the symptom is "details are visible but buttons can't be clicked")
- If a multi-root component must receive attrs, use `defineOptions({ inheritAttrs: false })` + `v-bind="$attrs"` on the root container; even then, keep layout classes off it
- Styles use `<style scoped>`; the only global stylesheet is `assets/main.css`
- Theme-related colors always use tokens; avoid "heavy borders" in dark mode (use `--mc-hairline` for hairlines instead of `--td-component-border`)
- Auth-page background (`components/common/AuthScene.vue`): solid base color + three pure-CSS effects (aurora / waves / grid); visitors pick color & effects from the palette in the top-right; preferences persist in `localStorage`
- Site-wide page background (`components/common/AppBackgroundPicker.vue`): preset color / custom color / local image + four textures (none / grid / dots / diagonal stripes); images are compressed via canvas to webp (jpeg when unsupported), stored as a data URL ≤1.5M characters in `localStorage`; the color is layered over the body's theme base color at 30% opacity, and applies uniformly to chat, settings, admin console, legal pages and the login / forgot pages (the auth page layers it on top of its own scene color & effects); **the only entry point is the "Appearance" section of the settings page** (the floating button in the chat header was removed per the information-architecture rules; it only affects the current browser). The stack is built in `stores/prefs.ts` `buildBgStack`: texture → color → image softening layer → image; **the body box is only viewport height** (`html/body/#app` all `height: 100%`), so the solid color / softening layers must `repeat` (a tiled solid gradient is seamless, otherwise pages taller than the viewport lose the tint in their lower half), while the image layer uses `background-attachment: fixed` to lock to the viewport — the variable is handed down to body as `--mc-app-bg-attachment`

### 8.1 UI Component Layer (UnoCSS + Ui*)

**Background**: early versions depended entirely on TDesign — heavy and unstylable. It is now a complete in-house loop: **in-house controls + UnoCSS atomic classes**, with forms, tables, pagination and declarative nodes all owned by the project and **no third-party component library** (TDesign removed 2026-12-19, Naive UI removed 2026-12-27); `--td-*` tokens are owned by `assets/tokens.css`, and icons live in `components/ui/icons.ts`.

| Layer | Location | Notes |
|---|---|---|
| Design tokens | `assets/tokens.css` + `assets/main.css` | complete light/dark `--td-*` palette owned by the project; `--mc-*` holds 7 font-size steps / 4 radius steps / 3 duration steps / 3 easing curves (incl. spring) / 3 shadow steps / overlay material |
| Atomic classes | `uno.config.ts` | colors **all map to `--td-*` / `--mc-*`**, light/dark follows automatically; radius maps `--mc-radius-*` (avoiding a clash with uno's built-in 8px) |
| Controls | `components/ui/` | 18 in-house `Ui*` components + 2 settings helpers + `icons`; includes the field shell `UiFormField`, `UiTable` and `UiPagination`; no component-library dependency at all |

```
UiButton  UiInput  UiTag  UiBadge  UiSelect  UiSlider  UiSwitch
UiCheckbox  UiInputNumber  UiTooltip  UiPopup  UiDialog  UiDialogHost
UiDrawer  UiMessageHost  (+ SettingsRow / SettingsSegmented)
```

**Two hard constraints when writing UnoCSS** (both learned the hard way):

1. **Never apply the `/alpha` modifier to a CSS variable.** `bg-success/12` does not work on `var(--td-success-color)` — it degrades to a solid color, and paired with same-colored text it becomes "invisible text". For tints use predefined steps: `bg-success-soft`, `border-brand-line` (built on `color-mix`).
2. **In-house buttons must explicitly set `border-none`.** `<button>` carries the browser default border (`2px outset`) and gray background, which shows up as a "white ring / white block" in dark mode; bordered variants use `border-1 border-solid` (the project has no preflight, so a bare `border` misses the edges).

**Motion**: all transitions come from tokens (`var(--mc-dur-*)` / `var(--mc-ease-*)`); a bare `ease-out` is treated as non-conforming. Slider thumb growth on drag, switch-knob spring, and button press `scale(0.97)` are already implemented inside the controls — business code doesn't need to care.

**Overlays & keyboard (`composables/useOverlay.ts`)**: when `UiDialog` / `UiDrawer` / `UiDialogHost` (global confirm) opens it locks body scroll (reference-counted, nestable), moves focus into the container, cycles Tab/Shift+Tab inside the container, and returns focus on close. All overlays register on a shared layer stack: **Esc closes only the topmost overlay** (a confirm dialog or dropdown inside a drawer never closes the drawer underneath), and only the topmost modal owns the Tab focus trap. `UiPopup` is non-modal and sits above modals (z-index 2700) so a `UiSelect` dropdown inside a dialog is never hidden behind the mask. `UiTooltip` flips below the anchor when there is not enough room above and clamps itself to the viewport. `UiSelect` is `role=combobox` + `role=listbox`, supporting ↑/↓/Home/End/Enter/Esc and `aria-activedescendant`, with options as `role=option` + `aria-selected`.

### 8.2 Media Messages (image / audio / video)

- **Send pipeline**: all `image` / `audio` / `sticker` / `file` / `video` uploads first request `/api/upload/presign`, then PUT directly to object storage (`withCredentials=false` to avoid CORS credential preflight failures) and use the returned `publicUrl` (the configured CDN domain); multipart is only the fallback. The upload card reads XHR `upload.onprogress` to show live bytes/percent. → `convStore.sendMedia(convId, 'image'|'audio'|'sticker'|'video', url)` → the WS `chat` frame carries only the URL.
- **Images**: after picking, compress via canvas (max edge 1600, webp q0.82); skip compression below 300 KB, keep the original if compression makes it larger, fall back to the original on failure. Click opens a lightbox, `Esc` closes it.
- **Audio**: recorded with `MediaRecorder`, **click to start / click again to stop** (press-and-hold conflicts with scrolling on mobile), 60s limit, recordings <1s discarded. The bubble width follows duration (148–236 px), the waveform is 24 peak bars, and only one clip plays at a time; webm's `duration=Infinity` is resolved by seeking to force the real value.
- **Voice waveform and drag-to-seek**: the waveform area is `.mc-voice__wave` with `role="slider"`, and bar heights come from the peak percentages in `voiceWaveform.ts` (silent segments keep a 12% floor). It is **never decoded eagerly** — before the first click only equal-height placeholder bars are rendered (zero requests); the first play or first drag does `fetch` → `decodeAudioData` → per-bucket absolute peak, normalised to 0–100, and closes the AudioContext immediately. Peaks are cached per URL in localStorage (`mc_voice_waveform`, max 200 entries) so re-entering a conversation shows the real waveform with no request. Dragging uses `pointerdown/move/up` (listeners on window so the pointer can leave the bubble; `touch-action: none` stops the page from hijacking the gesture), pauses on press and resumes on release only if it was playing. Keyboard: `←/→` (and `↑/↓`) ±1s, `Home/End` for start/end. Decode failure or a missing `AudioContext` only degrades to placeholder bars; playback is unaffected.
- **Video**: the "video" button in the input area picks a local file (`accept="video/mp4,video/webm,video/quicktime,video/x-m4v"`); the frontend first checks size against `site.maxVideoMB`, then `upload(kind=video)`; **no frontend transcoding**. The bubble uses the `VideoPlayer` custom player and **does not use a native `<video controls>`**: no `src` is bound before the first click (zero pre-requests, poster + placeholder play button), then it loads and plays automatically; the control bar has play/pause, a draggable progress bar, current/total duration, mute and fullscreen, shows on hover and auto-hides while playing, supports Space/←→/↑↓/m/f shortcuts, and pauses other media when it starts. The container stays fixed at `16:9` (`object-fit: contain`, portrait videos get black bars) — `DynamicScroller` relies on measured height, so expanding only after metadata arrives would make the list jump. First frames are cached by `videoPoster` / `videoPosterCache`, probing is throttled by `videoMetaQueue`, and auto-load / memory release are controlled by `videoAutoLoad` + `videoMemoryGuard`; the global video preview is async-loaded and stays out of the first-screen preload list.
- **Rendering**: `MessageRow` branches on `msgType` (`image` → image + lightbox; `audio` → `VoiceMessage`; `video` → `VideoPlayer`; `sticker` → sticker; `chatcard` → summary card + detail drawer; `call` → call-record card, caller side can tap to call again). Video right-click goes through the generic message menu (no "view full image / save image" specific entries).
- **Images**: bubbles use `content` directly (the main image). The browser already compresses to max edge 1600 / webp q0.82 before upload and the server no longer derives `_t.jpg` thumbnails, so bubble, lightbox, save and download share one file — no 404 fallback path is needed. Emoji stickers skip thumbnails as well.
- **Placeholder copy**: quote blocks, conversation-list previews, notifications, favorites and search results all render `[Image]/[Audio]/[Sticker]/[Video]/[Chat history]` by type — never expose the raw `/uploads/...` URL. A merged card's summary lines use the same per-type placeholders; snapshot bodies and URLs appear only in the detail drawer.
- **Pitfall**: images **must not** get `loading="lazy"` — `DynamicScroller` relies on measured item height; an unloaded image has height 0 → it never enters the viewport → it never loads (infinite loop). Virtual scrolling already guarantees only items near the viewport are rendered.
- **`min-item-size` must be close to the real row height (currently 88)**: an underestimated value makes the scroll position drift upward as real heights are measured (`scrollToBottom` then needs three corrective frames). Whenever the row height changes (padding/meta/bubble), adjust it too.

### 8.3 Stickers / Forwarding / Group Announcement / Group Files

| Feature | Key points |
|---|---|
| **Sticker packs** | a sticker is a "favorite relation + URL"; the file goes through `upload(kind=sticker)` (≤2 MB). The panel sits above the input box; one click sends it (`sendMedia(convId,'sticker',url)`), right-click deletes it. The message renders without a bubble background, as a 120×120 transparent image |
| **Message editing** | the right-click "Edit" entry is visible only for **own text messages within 5 minutes that are not recalled**; submission goes through the WS `edit` frame, and on `message_update` the local body is updated and "Edited" is shown. While the input area is in edit mode, sending attachments is disabled; if a `recall` frame hits the message being edited, edit mode exits immediately |
| **Forwarding** | right-click "Forward" → conversation picker (the current conversation disabled) → `forwardMessage()` copies `content + msgType` into a new message and flags it `forwarded`. It **does not quote the original**: recalling/deleting the original doesn't affect the forwarded copy. **Recalled messages cannot be forwarded** (it is checked again at send time in case one was recalled while the picker was open, otherwise recalled content would leak out) |
| **Merged forwarding** | multi-select (right-click "Select") → up to 20 messages → `buildMergeCard()` builds a compact snapshot → `convStore.sendCard()` sends it with `msgType='chatcard'`. `MessageRow` renders a fixed-height summary card (`MergeForwardCard.vue`); tapping it opens the full snapshot in a Teleport drawer (so the virtual list row never grows). Each item stores name / time / type / body (text truncated, media URL kept); total budget 11000 chars / 48 KB, over budget each summary is tightened down to 40 chars, and still-too-long input asks the user to select fewer messages. Recalled messages are skipped with a count. Cards skip the plugin render pipeline (`pluginRenders`) and use `[Chat history]` for quotes / previews |
| **Group announcement** | stored in `conversations.announcement*` (shared by all members). A collapsible bar at the top of the chat area shows the full text and publisher when expanded; the owner edits/revokes it in the detail panel |
| **Group files** | "Group files" in the detail panel: upload (`upload(kind=file)` ≤20 MB) → record → list (name / size / uploader); the uploader or the group owner can delete |
| **In-conversation search** | the "Search chat history" section at the top of the detail panel (L2: scoped to the current conversation): `UiInput` input → 250ms debounce → `searchApi.messages(kw, convId)` → result list (sender/time/keyword `<mark>` highlight). Clicking a result calls `convStore.openConversationAtMessage()` → writes `pendingJumpId` → `MessagePane` scrolls to it and highlights it (up to 10 pages back for old history, otherwise a toast). **Ctrl/Cmd+F** is kept: it goes through `layout.requestDetailSearch()` to expand the detail drawer (only in drawer mode and when collapsed) and focus the input; switching conversations clears the search state. The list-pane global search (people/groups/messages mixed) remains L1 |

> **Forward vs merged forward**: a single forward copies `content + msgType`; a merged forward is a separate `chatcard` message — compact per-message snapshots are stored as JSON in `content` (no new DB column or frame field), and tapping the card reveals the full snapshot. Snapshot bodies are truncated per item with a tightening total budget to stay under the plain-text 1000-char cap and the WS 64 KB frame limit; the server checks sensitive words and media URLs inside the snapshot and excludes this type from search. Later recall/deletion of the originals does not affect the card (same as a single forward).

**Failed sends & disconnects**: failed messages carry "Send failed · Retry" in their meta (for every conversation type; the click goes through `convStore.resend` and keeps quotes and @s); `ws.connected` together with `ws.hasConnected` decides whether the top "Reconnecting" bar shows — it only shows after a connection has succeeded once, so the first screen doesn't flash a yellow bar while connecting.

**Recall consistency (a `recall` frame must touch four places)**: ① the message itself gets `isRecalled` + `recalledAt`; ② the quote-block snapshot (`m.replyTo.id` hit) is marked recalled, otherwise others keep seeing the pre-recall body; ③ if that message is being edited, exit edit mode immediately (otherwise the server rejects it only at submit time); ④ when the conversation's last message is recalled, clear the preview and set `lastMessageType` to `recalled` (the list renders copy in the current language), and decrement the local unread count by 1 based on "whether that message was unread" (aligning with the server's `RecallUnreadAdjust`).

### 8.4 Favorites

`stores/favorites.ts` + `components/chat/FavoriteDrawer.vue` (`UiDrawer`). Right-clicking a message favorites it; the drawer lists favorites by favorite time descending, and supports jumping back to the original conversation and unfavoriting.

> **An empty list from the backend must be `[]`, not `null`**: Go's nil slice serializes to `null`, the frontend's `items.map()` then crashes and the whole drawer goes blank. Convention: every list endpoint returns an empty array, and the frontend store adds an `Array.isArray()` guard on top.

> **`isFavorited` is decided locally**: `ids` come from a single list fetch (explicitly requesting 200, the server defaults to 100). Once a user has more than 200 favorites, older messages still show "Favorite" — one click at that point is just a harmless idempotent write. A complete fix would need a server-side `GET /api/messages/:id/favorite` single-status endpoint, which is not implemented yet.

### 8.5 Consuming Operational Config (`stores/site.ts`)

`GET /api/site` (no login required) returns all publicly shareable config; `stores/site.ts` fetches it once, caches it and **refreshes every 30 seconds**:

- **Why poll**: maintenance mode may be switched on by the site admin while users are online. The backend blocks immediately (REST 503 / WS rejection), but the UI can only keep up through this 30-second probe — otherwise users would have to refresh manually.
- **Save bandwidth and renders**: polling is skipped while the page is hidden (`document.visibilityState !== 'visible'`) and resumed right away when it comes back; `refresh()` **shallow-compares** the returned fields and skips replacing the `config` object when nothing changed — `config` is subscribed to by message bubbles (`canRecall`), the input area (length cap), upload hints and many others, so replacing it wholesale would re-render the whole screen every 30 seconds.
- **Consumption points**: browser title and login-page brand name (`site.name`), registration entry visibility (`allowRegister`), input `maxlength` and character counter (`maxMessageLength`), right-click recall time window (`recallMinutes`, the whole entry is hidden when 0), oversized-image hint (`maxImageMB`), the email and verification-code fields on the registration page (`requireEmail` / `requireEmailVerify`, with the effective values supplied by the server).
- **Registration email verification**: `AuthView` renders the email row when `requireEmail` is true, and additionally the verification-code row when `requireEmailVerify` is true (`UiInput` + a send button whose label counts down to "{n}s to resend"); the request carries `email` / `emailCode` as needed. The cooldown seconds come from the server; the frontend only renders the countdown.
- **Maintenance interception**: `App.vue` renders `MaintenanceView` when "under maintenance && not admin && not on /login". Admins pass (otherwise the site admin locks themselves out) and `/login` passes (admins must be able to log in); the backend middleware is the hard guarantee, the frontend only keeps the UI in step.
- **Fetch failures use defaults**: the defaults are **conservative** (`allowRegister=false`, no email field rendered), and `site.loaded` controls entry visibility — the registration entry stays hidden until the config has arrived, so users don't fill in a form only to be rejected with 403/503. The maintenance state keeps the last successfully fetched value so a single failure cannot be misread as "maintenance over".

### 8.6 Local Cache Management (`composables/localCache.ts`)

The "Local cache" section of the settings page manages **Cache Storage only** (PWA static assets) and never touches credentials or preferences in localStorage:

- **Stats**: prefer `navigator.storage.estimate()` to get the origin's total usage in one call and subtract localStorage to approximate the static cache (no longer reading every cache entry with `blob()`); only when estimate is unavailable does it fall back to iterating `caches.keys()`. localStorage is estimated from its keys/values using `Blob` and is display-only, never cleared.
- **Clear**: removes all Cache Storage entries while keeping login, language, theme, layout, background and plugin data; confirmation goes through `DialogPlugin.confirm`. Static caches are regenerable, so offline resources are re-downloaded on the next visit.

### 8.7 Message Stream Reading Aids

- **Back to bottom / new message hint**: `MessagePane` maintains `stickToBottom` + `unseenCount`. When scrolling up through history a "Back to bottom" button appears at the bottom-right; messages arriving meanwhile turn it into "N new messages" (capped at 99+), and clicking it scrolls to the bottom and calls `markRead`.
- **New messages must not be detected by array length**: loading history upward **prepends** items, so the length grows while the last message id stays unchanged; instead the code watches the "id of the last persisted message" and ignores decrements caused by conversation switches / clears. Messages sent by the current user (`senderId === current user`) jump straight to the bottom, so a sent message never leaves the view stranded mid-history.
- **Tab title**: `App.vue` aggregates unread counts of non-muted conversations; under `/chat` with unread it sets `(N) site name`, other routes restore the site name; `stores/site.ts` no longer writes `document.title` directly (otherwise the 30-second poll would overwrite the unread prefix).

### 8.8 Shared Formatting & Clipboard (`composables/format.ts` / `composables/clipboard.ts`)

These two modules are the **only** allowed entry points; new pages must not re-implement their logic:

- **`format.ts`**: `formatHm` (HH:mm), `formatMonthDay` (M/D), `formatMonthDayHm` (M/D HH:mm), `formatFullHm` (YYYY/M/D HH:mm), `formatYmd`, `formatLocaleDateTime` (admin tables — `—` for empty, raw text for unparsable input), `formatDateLabel` (message date separators; the today/yesterday labels are passed in by the caller so i18n stays in charge), `formatDuration` (mm:ss) and `dayOffset` (0=today / 1=yesterday / -1=older). All of them accept an ISO string, a timestamp or a `Date`, and return an empty string instead of `Invalid Date`. Before this batch the same `padStart` snippet was duplicated in 10 places and `toLocaleString` in 3, so a format change was easy to miss.
- **`clipboard.ts`**: `copyText(text): Promise<boolean>`. `navigator.clipboard` only exists in a secure context (https / localhost) and is `undefined` on plain `http://` intranets — six call sites called it directly and only the message bubble had an `execCommand` fallback, so every other "Copy" button failed there. The helper now tries the async API first and falls back to `document.execCommand('copy')` (temporary textarea, cleaned up afterwards); callers only branch on the boolean result.
- **Avatar fallback colours** live in `config/avatar.ts` (`AVATAR_FALLBACK_COLOR` brand blue / `GROUP_AVATAR_COLOR` group green) instead of being scattered across component templates.

---

### 8.9 Mobile & Safe Areas (<768)

A set of rules that regress easily on phones; follow them whenever the chat page is touched:

- **One source of truth for breakpoints**: 480 / 768 / 1024 / 1280 (`assets/grid.css` + `ui-design.md` §3.6). Write media queries as **`(max-width: 767px)` / `(min-width: 768px)`** (complementary, no 1px gap). **Never `max-width: 768px`** — at exactly 768px the back button shows while both columns are still laid out, which is neither layout. When JS needs the same breakpoint use `composables/useMediaQuery.ts` instead of duplicating the number
- **Safe areas**: `index.html` sets `viewport-fit=cover` + `interactive-widget=resizes-content`; `main.css` defines `--mc-safe-top/right/bottom/left` from `env(safe-area-inset-*, 0px)` and applies them once on `body`, so the header, composer and drawers stay clear of the notch and home indicator. **`position: fixed` overlays do not inherit that body padding** (`UiDialog` / `UiDrawer` / `UiMessageHost` / forward picker / upload stack) — new full-screen overlays must reference the tokens themselves (`padding: max(24px, var(--mc-safe-top)) …` or `padding-bottom: var(--mc-safe-bottom)`)
- **Use `dvh` for viewport height**: `html/body/#app` carry both `height: 100%` and `height: 100dvh` (older browsers ignore the latter); same for dialogs, drawers and the fullscreen video player. On phones `100vh` is the height *after* the URL bar hides, so the composer ends up behind it
- **Form controls need `font-size >= 16px`**: iOS Safari zooms the whole page when a smaller control gets focus and never zooms back. The mobile media query in `main.css` raises `input/textarea/select` to 16px — the selector deliberately carries two `:not([type=…])` to reach specificity (0,2,1) and beat UnoCSS `text-[13px]` (0,1,0); the composer textarea has its own rule. Input wrappers need `min-w-0` as well, otherwise the enlarged intrinsic width blows out flex rows such as “search field + button”
- **Single-column mutual exclusion**: below 768px `ChatLayout` uses the `has-conv` class to show either the list or the message pane; once a conversation is open the icon rail is hidden too (`has-conv :deep(.app-rail) { display: none }`, returning via the message header back button), giving the full width to bubbles and the composer. The list must be `flex: 1 1 auto; width: auto` (it is otherwise fixed to 300px via `--mc-w-conv`, which leaves a bare strip on 390px screens and clips its right half on 320px ones); with `not(.has-conv)` the whole main column is `display: none` — hiding only its children leaves a dozen-pixel sliver
- **Hide the resizer together with its pane**: when the group pane collapses (<1024) or the conversation pane does (<768), the matching `PaneResizer` (`.mc-resizer--group` / `.mc-resizer--conv`) must be `display: none` too, otherwise a dead 6px drag handle stays on screen
- **Rail width is a token**: `--mc-rail-w` is 56px on desktop and 48px below 768px; `AppRail` width and the drawer's `left` offset both read it — do not hardcode it
- **Header actions go through a slot, not a floating overlay**: the call / detail entries at the top right of a conversation render through `MessagePane`'s `#actions` slot and take part in the flex layout (the title truncates first). Historically they were three absolutely positioned buttons (`right: 90/52/14px`) that ran over long group names and, with a docked detail pane, floated above the detail column — do not reintroduce that
- **Narrow screens must expose the detail entry**: below `lg` the detail pane is force-collapsed and only exists as a drawer; with `panes.detail.drawer === false`, `layout.open('detail')` returns early (tapping does nothing). `ChatLayout.openDetailPane()` calls `setDrawer('detail', true)` first, and the entry is shown when `drawer || narrow`. The drawer also gets an explicit close button (there is no Esc on a phone)

---

## 9. Plugin Runtime

`composables/usePluginHost.ts` is the most complex part of the frontend:

- One **sandbox iframe** per plugin (`sandbox="allow-scripts"`, **without `allow-same-origin`**); plugin code cannot touch the host DOM directly; the iframe is an opaque origin with no access to the host's localStorage / cookie / JWT
- **Injection must use `srcdoc`**: without same-origin the parent page has no right to manipulate the iframe document, so `document.open/write` throws `SecurityError` and the old blob URL + `document.write` approach no longer works; `bootHtml` escapes `</script` and `<script` in the plugin code before writing it in
- **CSP narrows the network egress**: `default-src 'none'`, `script-src/style-src 'unsafe-inline'`, `img-src data:`, and `connect-src` allows only the manifest's `allowedHosts` (`'none'` when undeclared), with `base-uri/form-action/frame-src/object-src/worker-src` disabled
- **Permission filtering**: `API_PERMISSION` governs each SDK method; `EVENT_PERMISSION` makes `message:new` / `message:recall` / `presence` deliver only to plugins holding `message:read`; without `message:read` the `ui:actions` callback receives only message metadata, never the body
- **Bare `fetch` is dead**: plugins must switch to `mc.request` (the repository's SDK object is named `api`, and its method is `api.request`), sent by the host page under both `allowedHosts` and the target site's CORS. The SDK object injected by the host is named `api`, so plugin code calls `api.request(url, opts)` (typed as `McApi`); `mc.request` refers to this same method. The host-side `request` accepts http(s) only, and `hostAllowed` matches exactly or by `*.` suffix
- **Concurrent startup**: the code of all enabled plugins is fetched **concurrently** (`Promise.all`) and only then mounted in order — serial `await` would make the Nth plugin wait for all the earlier ones (5 plugins × 200ms ≈ 1 second); a single plugin failing only logs and toasts, without blocking the rest
- Communication goes through `postMessage`; the host validates origin & message structure before processing
- Plugin UI uses **declarative descriptions** (`components/declarative/index.ts`): plugins only say "put a button / text / image here"; the host renders with whitelist components, so plugins never get arbitrary HTML; there are 22 whitelist components defined by `ALLOWED_COMPONENTS` in `composables/plugin/uiDesc.ts` (including the host-rendered `markdown` rich-text component, which forbids `v-html` and allows only `http(s)` links)
- **Extension points**: menu items registered through `registerMessageAction` are appended to the message right-click menu (key prefix `plug:<pluginId>:<actionId>`, and `MessagePane` only dispatches events to the registrant); `conv:read` provides a read-only context (`me/conv/messages.recent`), `ui:host` provides `nav.*` and `toast`. **`messages.recent` only exposes persisted, visible messages** (optimistic/failed ones are filtered out and recalled messages get an empty `content`), so plugins can never obtain the recalled body
- **Language**: plugins can be written in TypeScript; the server transpiles them to plain JS, so no compilation happens on the sandbox side; type declarations live in `plugins/modernchat-sdk.d.ts`
- Uninstalling a plugin tears down the iframe, removes event listeners and cleans up state (panel and menu actions included), returning to the plain-text kernel

---

## 10. Testing Status & Suggestions

**Status**: the frontend now has Vitest automated tests (`npm test` runs `vitest run --pool=forks`; under Node 26 the default threads pool hangs, so forks is required). There are 53 spec files / 553 cases (2027-01-02), covering E2EE crypto & on-device Agent envelopes (`optional/e2ee/crypto.test.ts`, `core/message/agentEnvelope.test.ts`, `optional/agent/preset.test.ts`), conversation ordering/backfill/message merge/local search/site config shallow compare (`stores/*.test.ts`), message rules/virtual-list item reuse/merge-forward snapshots/plugin market (`lib/messageRules.test.ts`, `components/chat/*.test.ts`, `declarative/markdown.test.ts`), narrow toast interface (`lib/notice.test.ts`), plugin sandbox/permissions/UI description validation (`composables/plugin/*.test.ts`), network layer incl. caller cancellation/reconnect backoff/safe redirect (`core/network/*.test.ts`), upload timeouts & retry (`api/upload/index.test.ts`) and API path building (`api/paths.test.ts`), local caches (`lib/storage/*.test.ts`), client identity (`lib/clientIdentity.test.ts`; HTTP client-identity injection in `core/network/http.test.ts`), formatting/download/overlay controls/call logic & quality tiers/group calls/video & voice logic/deep-link parsing/i18n key parity.

**Browser-level smoke (Playwright)**: `npm run test:e2e`, configured in `web/playwright.config.ts`, cases in `web/e2e/`.

- **Only verifies failure modes happy-dom cannot cover**: whether the app boots in a real browser (module load order, style entry, top-level `await`, inline scripts in `index.html`), whether route guards really redirect, and whether startup throws uncaught errors. These cause a blank page while unit tests stay green.
- **No backend or MySQL dependency**: all `/api/**` requests are stubbed with `page.route`, and `/ws` is closed via `page.routeWebSocket`. CI therefore needs no service stack and stays deterministic regardless of database contents. Real persistence / dual-end encryption scenarios belong to another integration layer and stay out of this job.
- **Runs on the vite dev server** (launched by Playwright, port 5199): smoke answers "does the source boot in a browser", and the dev server is tens of seconds faster than build + preview.
- **Two gotchas**: (1) vite's base is `/app/`, so `baseURL` must include it or `/login` lands at the site root; (2) local Node resolves `localhost` to `::1` first, so `webServer.url` set to `127.0.0.1` never becomes ready.
- The CI `e2e` job is separate from the `web` job (browser install cached separately, trace uploaded on failure for replay).
- Vitest's `include` is narrowed to `src/**/*.test.ts` (see the `test` section in `vite.config.ts`); otherwise the default pattern matches `e2e/*.spec.ts` too, and the two runners fight over the same specs, making `npm test` fail outright.

Quality gates are `npm run type-check` + `npx oxlint . && npx eslint .` + `npm test` + build (+ CI's `npm run test:e2e`). Add a spec when fixing a bug or adding a feature instead of relying on type checking alone (historically `PluginDrawer`'s `v-model` bug passed type checks and only surfaced on real clicks).

---

## 11. Contract Boundaries with the Backend

- **Types**: `web/src/types/proto.ts` maps 1:1 to `server/internal/model/view.go` (field names, types, enums); changing one side requires changing the other
- **WS frames**: `proto.ts`'s `ClientFrame` / `ServerFrame` correspond to the backend's uplink/downlink handling in `ws/dispatch.go`; `contracts/ws-frames.json` is the golden sample shared by every client, `contracts/ws-frames.schema.json` constrains its structure with JSON Schema, and CI runs `npm run check:contracts` to validate each frame (field types, required fields, enums, stray fields, timestamp format). Note that `read` / `typing` / `recall` / `reaction` have different shapes per direction, so the schema keeps `C_` / `S_` prefixed definitions apart
- **Errors**: the backend returns `{ error, code? }`; `core/network/http.ts` normalizes it into `ApiError`; Chinese errors map to English in `i18n/errors.ts`. `fetch` network-layer failures are wrapped as "network connection failed", and non-401 failures **never** clear the login state (only 401 clears the token and redirects to login, carrying `?redirect=` to return to the original page). Caller-initiated cancellation (`AbortSignal`) throws `AbortError` as-is instead of an `ApiError`, so callers can tell "gave up" from "failed, retry"
- **Client identity**: parsed in `lib/clientIdentity.ts` (UA → browser | OS, `mc_device_id` persistent device ID, package version) and injected into `core/network/http.ts` by `main.ts` via `configureHttpDeps()` as the REST headers `X-Client-Platform` / `Type` / `Version` / `Device-ID`, while `stores/ws.ts` uses the same `CLIENT_IDENTITY` for the WS handshake query; Web is fixed to `platform=web`. The server uses these to distinguish devices in the session list; desktop / mobile builds just set their own identity — no backend change needed
- **Sessions**: `authApi.sessions()` / `authApi.revokeSession(id)` map to `GET` / `DELETE /api/me/sessions`; revoking the current device clears the local token and disconnects WS
- **Network egress**: all business requests go through `core/network/http.ts`; requests that must survive page unload (logout's expired-cookie Set-Cookie) use `keepalivePost()` — Bearer included, no timeout. The plugin SDK proxy (`credentials:'omit'`) and message-image blob downloads are intentional raw `fetch` calls with inline rationale; no other raw `fetch` outside `core` is allowed
- **API change workflow**: update [后端需求规格.md](后端需求规格.md) first → then the backend & `proto.ts` → finally the frontend

## 12. Information Architecture (Which Layer Does a New Entry Belong To)

Don't pile buttons onto the UI. Every new entry must be classified by the three layers below — **don't decide by feel**:

| Layer | Location | What belongs here | Test |
|---|---|---|---|
| **L1 Main UI** | icon rail + list pane | actions used repeatedly while chatting: switching views, search, starting a new conversation | used many times a day |
| **L2 Context panel** | `DetailPanel` (right) | actions aimed at **the current conversation or the current member**: in-conversation search, renaming a group, transfer ownership, removing members, leaving a group | tightly bound to the current conversation |
| **L3 Settings page** | `SettingsView` | global, low-frequency, one-time configuration: account profile, signed-in devices (session list), appearance theme, language, plugin management, admin console, about, logout | global / low-frequency / only for the user or an admin |

Three hard constraints:

1. **High-frequency actions must not hide inside secondary menus.** "Add friend / New group chat" stay on the `+` at the top of the list pane (`ConvSidebar`) — don't bury them in some "More": users will think the feature is gone.
2. **Low-frequency configuration must not take icon-rail space.** Plugin management and the admin console have moved from the icon rail into the settings page (the admin section is visible only when `auth.isAdmin`).
3. **A moved entry must keep the feature reachable.** For example, the plugin panel belongs to the chat page, so the settings page navigates back with `router.push('/chat?panel=plugins')`, and `ChatLayout`'s `onMounted` reads `route.query.panel`, auto-expands the drawer and clears the query — avoiding the "changed it and now can't find the feature" situation.

The icon rail currently has only 4 items: avatar (profile card), chat, contacts, settings. **Before adding another icon, ask: isn't this an L2 or L3 thing?**

## 13. Adjustable Layout (Width + Docked/Drawer)

The three zones of the chat page (group pane / conversation list / detail panel) all support **two modes** and **arbitrary width**:

| Mode | Behaviour |
|---|---|
| **Docked** | participates in flex layout and occupies a fixed width; draggable splitters between zones |
| **Drawer** | leaves the layout and floats above the main area (`position: absolute`), without squeezing the message area; collapses on mask click or `Esc` |

**Interaction**:

- Drag a splitter → resize that zone (`PaneResizer`, with keyboard ←/→ and Shift to accelerate)
- Double-click a splitter → toggle between "docked / drawer"; **switching to drawer expands it immediately** (otherwise the zone would vanish and users would think the feature is gone)
- Settings page "Layout" section → sliders for width, a segmented control for mode, and one-click restore to defaults
- In drawer mode, the "chat / contacts" buttons in the icon rail expand/collapse that drawer; the detail drawer's entry is the button at the top-right of the main area

**State**: `stores/layout.ts` persists `{ panes: {width, drawer}, opened }` to `localStorage.mc_layout`, so width, mode and expanded state **survive reloads**. Drawers are mutually exclusive (several open at once would overlap each other).

> Implementation note: each zone component writes its width as `width: var(--mc-w-conv, 300px)` (the default matches the historical hardcoded value so the first screen doesn't jump), and the actual width is handed down as an inline CSS variable on `.mc-layout`.

## 14. Performance strategy (2026-11-23)

**Images**: avatars go through `AvatarBadge` (thumbnail first, `loading="lazy"` + `decoding="async"`, initials fallback). Message images intentionally skip lazy loading because DynamicScroller needs item heights; they only use `decoding="async"`. Message images are compressed to WebP before upload (max edge 1600, q0.82; small images and GIFs skipped), and the server applies the same WebP conversion as a fallback so mobile / third-party clients get the benefit too — either side failing just keeps the original. Custom backgrounds are compressed to WebP (JPEG fallback) with a 600 KB data-URL cap (was 1.5 MB) — localStorage writes are synchronous, so a large string is a main-thread long task. The empty-state mark declares `width/height=32` to prevent CLS; the auth scene no longer probes a nonexistent `login-bg.jpg` and reuses the configured `appBgImage` instead.

**Chunking / Tree Shaking**: all 10 main-app routes use `() => import()`; framework core is pinned to `vendor`; local icons in `components/ui/icons.ts` follow the route/async chunk that imports them; **no component-library chunking** (the project no longer depends on any component library).

2026-12-14 first-screen pass: `App.vue` no longer statically imports the conversations store (the tab badge moves to a lightweight `stores/badge`, saving 17.9 KB gzip), component-library copy/theme stay out of the entry (now `NaiveConfig` provides `zhCN`/`enUS` and light/dark overrides inside auth/admin routes); sidebar search results use semantic `button` rows; `VideoPlayer` / `MergeForwardCard` / `ImageLightbox` also moved to `defineAsyncComponent`, and the login page's `qrcode` is imported only when the scan dialog opens, shrinking the chat route chunk from 33.6 to 29.1 KB gzip and removing 8.6 KB gzip from the login route. The plugin host now loads through `pluginHostLazy`: chat bootstrap only fetches the active-plugin list, and a site with no enabled plugins never downloads `usePluginHost` (11.3 KB gzip); plugin messages wait for `whenPluginHost()` instead of failing permanently. Plugin message rendering (`DeclarativeNodes`) is async too, so the Naive UI controls and markdown parser (6.8 KB gzip) load only when a plugin message actually renders. The first screen is 14 requests and drops from 133.0 to 90.7 KB gzip (-31.8%). The plugin declarative renderer's `Select`, previously statically imported via `MessageRow` and pulled into the chat first screen, is now loaded on demand by `DeclarativeSelect.vue` via dynamic `import('naive-ui/es/select')` for `NSelect` (falling back to a native `select` on failure), loading only when a plugin renders a `select` node. The marketing site's three pages are route-level lazy, `marked` is dynamically imported with a module-level cache, and page CSS (home/docs/market) is imported by each view. The inflated `chunkSizeWarningLimit: 900` was removed. Measured: first-load JS 244 KB single bundle → `index 34 KB + vue-vendor 151 KB` (vendor is long-cached), parser 37 KB only on docs; first-load CSS 37.6 KB → 22.2 KB.
2026-12-16 chat dialog split: `E2EEPanel`, `AgentManagerDialog`, `AgentApprovalDialog` and `AddFriendDialog` moved to async components and now mount only when opened. Chat-route JS gzip drops from 33.14 to 29.25 KB and CSS from 7.96 to 7.23 KB; the E2EE settings and Agent workflows no longer make every chat user download their code.
2026-12-16 message-stream item pass: `DisplayItemBuilder` reuses date/message item objects, so a single new message no longer allocates 800+ `DisplayItem`s. Stable references let DynamicScroller handle only the changed tail instead of invalidating the whole measured list.
2026-12-16 conversation sidebar hot-path split: the ordering cache moved into `stores/conversations`, and a WS message only moves the current conversation to its correct position; `ConversationRow` isolates per-row draft, presence, preview and unread work. The sidebar no longer sorts the whole list and re-renders every row for each message.
2026-12-16 reconnect backfill write consolidation: `collectBackfillMessages` gathers up to 10 pages first and `catchUp` merges once at the end; networking remains serial, but local sorting, indexing and rendering drop from 10 rounds to 1.
2026-12-19 UI component library migration: TDesign removed completely (`tdesign-vue-next` / `tdesign-icons-vue-next`) and replaced with Naive UI (2.45.3); `--td-*` tokens are project-owned in `assets/tokens.css`; icons became local inline SVGs. Production build: entry `index` 5.35 KB gzip, `AuthView` 4.47 KB, `AdminView` 59.96 KB, declarative renderer 8.06 KB, Naive theme/config shared chunk 21.04 KB gzip (loaded only by auth/admin/declarative), chat entry loads no component library; Vitest 33 files / 309 tests, `vue-tsc`, `oxlint`, `eslint` and `build` all pass.

2026-12-27 Naive UI removed; the UI layer is fully in-house: declarative nodes use `Ui*` controls, auth/forgot forms use `UiFormField` with an in-house `validators` map (`UiInput` gained a `blur` event), and the five admin tables use the new `UiTable`/`UiPagination` (generic SFC, keeping the `colKey`/slots/pagination/row-click contract). `naive-ui`, `NaiveConfig`, `naiveTheme` and `NaiveTable` are gone. Production build: `AdminView` chunk 579.82 kB → **106.00 kB** (gzip 154.64 → **24.35 kB**), total output gzip 503.8 → **377.5 KB**; details in the design doc §13.49.

**Critical render path**: both `index.html` files inline the anti-flash theme script in `<head>` (module scripts are deferred), with no font blocking (system font stack). Vite automatically injects `modulepreload` and CSS `<link>` tags — no manual preload needed.

**Long tasks / forced reflow**: `MessagePane`'s scroll callback is rAF-throttled (one `scrollTop/clientHeight/scrollHeight` read per frame, cancelled on unmount). Large Markdown parses yield via `requestIdleCallback` before `marked.parse` + three regex passes. Existing good practices stay: virtual scrolling, background-tab skip in scroll/heartbeat/QR polling, no `deep: true` watchers.

### 14.1 Media streaming

Media travels as URLs over HTTP Range, never through WS (64 KB frames carry URLs only). `/uploads` uses the stdlib `FileServer` for Range/206, with `private, max-age=31536000, immutable` caching and an ETag derived from mtime+size. Uploads are already streaming (`MultipartReader` → `SaveStream` → atomic rename), with no whole-file `io.ReadAll`.

Audio uses `preload="none"` and binds `src` only on first click — history voice messages issue zero metadata requests (waveforms likewise decode only on first play/drag). Durations and waveform peaks are cached per URL in localStorage (max 200 entries each, both on the shared bounded cache in `lib/storage/boundedCache.ts`), and the webm `Infinity` seek hack remains. Video uses `VideoPlayer` (click to load + autoplay) with a fixed 16:9 placeholder and cached poster frames; merged-forward media also uses `preload="none"`. Images/stickers show a skeleton container then fade in on decode (opacity only, no reflow). The @-mention member warm-up runs in `requestIdleCallback` so it doesn't compete with first-screen media.

Not done (poor benefit/risk): server-side video transcoding/multi-bitrate, image thumbnail tiers (the `_t.jpg` derivation was deliberately removed), and content-hash instant upload — all require storage/protocol changes and are separate work items.

### 14.2 Layout stability (CLS)

Lighthouse once reported CLS 0.751 (FCP/LCP 0.5 s, TBT 240 ms). The root cause was async content being inserted into — or replacing — already visible regions, not slow images. Current rules:

| Location | Symptom | Fix |
|---|---|---|
| Website `App.vue` + `site.css` | Before the route chunk loads only the nav and footer exist; inserting content pushes the footer down | `.site-main { min-height: calc(100vh - var(--nav-h)) }` fills the first screen so the footer stays off-screen |
| Website `DocsView.vue` + `docs.css` | A one-line loading message is replaced by a full Markdown document | `.md { min-height: 60vh }` reserves the body height so the pager/footer don't jump |
| Web `AuthView.vue` | The SSO button appears after an async status probe and pushes the links down | Always render the button while on the login screen; hidden state uses `is-placeholder` (`visibility: hidden`) instead of inserting a node |
| Web `MessageRow.vue` | Natural image height expands the message row | Fixed 4:3 container with `object-fit: contain`; height is identical before/after decode |
| Web `MessagePane.vue` | The typing hint adds/removes 22 px and moves the composer | Render it as an absolutely positioned overlay above the composer |
| Web `App.vue` | An async maintenance flag replaces the whole RouterView | Render the maintenance screen as a `position: fixed` overlay; the underlying view stays mounted and out of layout calculations |

Register-form email/invite fields still appear with the site config, but switching to register mode is a user action (CLS ignores shifts within 500 ms of input), so no permanent blank space is reserved. `DynamicScroller`'s `min-item-size=88` stays unchanged — fixing media row heights removed most of the estimation error, and inflating it would overestimate ordinary text rows. **Message images must still avoid `loading="lazy"`**, otherwise the virtual list cannot measure their height.

### 14.3 Agent runtime P0 frontend (2026-12-15)

- **Separation**: `stores/agents.ts` owns Agent REST (my Agents / conversation binding / audits) and the `AgentBrief` cache; message and streaming-run state stays in `stores/conversations.ts`, so the two stores do not import each other.
- **Streaming bubble**: `agent_start` creates a temporary `Message` with a negative id (`senderKind='agent'`, `clientMsgId='ar-<runId>'`, `agentRunId`); `agent_delta` appends text after deduping by `(runId, seq)`. On `agent_end` or the final `message` frame the temporary message is replaced by the server `messageId` instead of adding a duplicate. `streamTick` drives auto-scroll only (the temporary id does not change, so the `lastMessageId` watcher never fires).
- **Reconnect**: `resync` / `openConversation` call `GET /conversations/:id/agent-runs`, rebuild bubbles for `status=running` runs via `afterSeq=0`, and drop the temporary bubble when the final message has already arrived through `loadLatest`. Live and replayed frames dedupe by seq.
- **Entry points**: the composer toolbar's Agent button lists Agents bound to the current conversation and enabled; selecting one shows a "Talking to X" chip and sends `agent.invoke`, while the prompt is still persisted as the invoker's normal message. `AgentManagerDialog` creates/enables/deletes/binds Agents; binding changes broadcast `conv_change{meta:true}` and refresh the `AgentBrief` cache.
- **Safety and degradation**: Agent output is plain-text interpolation only (no Markdown, no `v-html`); E2EE conversations disable the entry point (the server also rejects); missing Agents/bindings or API failures keep the entry usable with an explicit empty state instead of a blank screen.
- **Verification**: `vue-tsc`, `oxlint`, `eslint`, `vitest` (192 tests) and `npm run build` pass; the full register → create Agent → bind → stream flow needs MySQL plus an AI upstream and belongs to integration verification.

#### 14.3.1 Agent tool approval card (P1)

- When `agent_tool_call` carries an `approvalId`, `stores/conversations.ts` records the approval state (`agentApprovals`); `agent_approval` updates `pending/approved/rejected/timeout/canceled`. `AgentApprovalDialog` inside the composer shows the tool, risk, argument summary and Approve/Reject buttons; decisions go through the `agent.approve` uplink.
- Approval cards are not stored in the message table: reconnect restores them from `agent_runs` `tool_call`/`approval` events by `(runId, seq)`. Closing the dialog is a local dismiss only; the approval stays pending server-side until a decision or the 2-minute timeout.
- Read-only tools (`conv_search`) show no card; Agent writes execute only after approval, and rejection/timeout feeds "not approved" back to the model as the tool result without external side effects.

#### 14.3.2 On-device Agent (P4)

- **Model backend (confirmed 2026-12-15)**: the browser's built-in AI is the default; no WebGPU/WASM weights are bundled, and a deterministic echo is used when unavailable.
- `core/message/agentEnvelope.ts` defines the pre-encryption Agent envelope `{v:1,kind:"agent",agent,text}`; `optional/agent/ondevice/agent.ts` prefers the browser's built-in AI (`window.ai.languageModel` / `LanguageModel`) and falls back to a deterministic echo, always without network requests.
- `stores/conversations.ts` `sendAgentLocal`: sends the prompt as a normal E2EE message first, then decrypts local history, generates the reply, wraps it in the envelope, encrypts via `wireContent` and sends it as a normal `chat`; `pushAgentEnvelope`'s optimistic message carries `senderKind='agent'` and sender snapshots, preserved when the server echoes ciphertext.
- All decrypt paths go through `applyPlainToMessage`: an envelope sets `senderKind/senderAgentName/senderAgentAvatarColor`, otherwise plain text. `MessageRow`'s `mine` is false for Agent bubbles so they render on the left.
- **Zero-plaintext guard**: `pushAgentEnvelope` requires `isCipher(wire)` before sending; on failure it marks the message failed and sends no frame. The backend integration test `TestE2EEAgentEnvelopeStoresOnlyCiphertext` asserts no plaintext in DB, search or preview.
- The Agent picker in E2EE conversations shows "On-device Agent (experimental)" and sends via `sendAgentLocal`; non-E2EE conversations still use the server-side `agent.invoke`.

#### 14.3.3 Agent market deep link (P5)

- `optional/agent/preset.ts` parses `/app/chat?agent-name=&agent-prompt=` and clamps to server limits; `ChatLayout` consumes it on mount and query changes, calls `agents.openManager(preset)` and strips the query.
- `managerOpen/managerPreset` in `stores/agents.ts` are shared state; `AgentManagerDialog` in `MessageComposer` reads them, prefills name/system prompt but never auto-creates — the user clicks Create to persist and bind to the current conversation.
- Market data lives in `plugins/agents.json`, synced to `website/public/content/plugins/agents.json` by `scripts/sync-plugins.mjs`; `index.json` stays plugins-only. `PluginsView` fetches both files, renders the Agent section and generates the deep link. The link carries metadata only, never code.
