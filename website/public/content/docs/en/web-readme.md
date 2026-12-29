# ModernChat Web

ModernChat frontend (Vue 3 + Vite + TypeScript + Pinia + Vue Router + UnoCSS + in-house `Ui*` controls).

Positioning, plugin development and upgrade deployment are in the root [README](../README.md); the full design is in [docs/architecture/设计文档.md](../docs/architecture/设计文档.md); API fields are in [docs/backend/后端需求规格.md](../docs/backend/后端需求规格.md); frontend structure/interaction conventions are in [docs/frontend/前端技术方案.md](../docs/frontend/前端技术方案.md).

> The frontend needs the backend on `:8080` to log in and exchange messages (Vite proxies `/api` / `/uploads` / `/ws`).

## Commands

```sh
npm install        # install dependencies
npm run dev        # dev server :5173 (/api and /ws proxied to :8080)
npm run build      # type-check + production build (dist/) + .gz/.br
npm run type-check # vue-tsc only
npm test           # Vitest unit tests (vitest run --pool=forks; forks is required under Node 26)
npm run lint       # oxlint + eslint
npm run format     # prettier for src/
```

> ⚠️ Both `lint` sub-scripts (`lint:oxlint` / `lint:eslint`) pass `--fix` and **rewrite source files**.
> To check without modifying, use `npx oxlint .` / `npx eslint .` (without `--fix`).

## Structure

```text
src/
├── main.ts                 # app assembly: pinia / i18n / router
├── App.vue                 # root: RouterView + global styles + unread badge
├── core/                   # kernel: sync-importable, no third-party crypto and no browser-only APIs
│   ├── network/            # network layer (single outbound; business only goes through it)
│   │   ├── http.ts         # fetch wrapper: Bearer injection, error normalization, 401 clears token/session
│   │   ├── upload/         # upload layer: task / xhr / retry / presign / env / tracked
│   │   ├── endpoints/      # domain API registry: auth/user/conv/media/favorite/search/plugin/admin/e2ee/agent…
│   │   ├── ws.ts           # WS transport kernel (connect/heartbeat/full-jitter reconnect/graceful 1001)
│   │   └── safeRedirect.ts # in-site redirect whitelist
│   ├── codec/bytes.ts      # base64url / UTF-8 / byte concat (zero dependencies)
│   ├── message/            # envelope (enc1./enc2. detection) + agentEnvelope (on-device Agent JSON)
│   └── storage/idb.ts      # IndexedDB opener
├── optional/               # optional layer: dynamic import() only, never in the main bundle
│   ├── e2ee/               # X25519 identity, conversation key wrapping, AES-GCM envelope (noble split out)
│   └── agent/              # ondevice/ (built-in browser model adapter) + preset.ts (market deep link)
├── i18n/                   # index.ts / zh-CN.ts / en-US.ts / errors.ts (Chinese errors → English)
├── features/               # module boundaries (chat / contacts / settings, each has README)
├── stores/
│   ├── auth.ts             # token, current user, isAdmin
│   ├── ws.ts               # WS connection, heartbeat/reconnect, online set, frame dispatch (user_change/e2ee_state/agent)
│   ├── conversations.ts    # conversation list, message cache, unread, optimistic messages, reply/edit/reaction, Agent bubbles
│   ├── friends.ts          # friends & requests
│   ├── favorites.ts        # favorite id set + drawer
│   ├── e2ee.ts             # identity key, conversation keyring, encrypt/decrypt, E2EE toggle
│   ├── agents.ts           # Agent management / binding / audit REST and AgentBrief cache
│   ├── badge.ts            # tab unread badge
│   ├── plugins.ts          # plugin list
│   ├── prefs.ts            # language / theme / auth-scene background / app-wide page background
│   ├── layout.ts           # widths of the three panes / docked / drawer
│   └── site.ts             # GET /api/site public config (30s poll + ETag)
├── composables/
│   ├── useWebSocket.ts     # connect on mount, disconnect on unmount, bind uplink
│   ├── usePluginHost.ts    # plugin sandbox host: iframe + postMessage bridge + permission whitelist + UI description validation
│   ├── plugin/             # uiDesc / permissions / sandbox submodules
│   ├── pluginHostLazy.ts   # skip downloading the host chunk when no plugin is enabled
│   ├── notifications.ts    # desktop notifications / Web Push
│   ├── announcement.ts     # local read position for site-wide announcements
│   ├── localCache.ts       # Cache Storage stats & clearing
│   ├── format.ts / clipboard.ts / download.ts
│   ├── useOverlay.ts       # overlay focus trap / body scroll lock
│   └── useAppI18n.ts       # t (copy) + te (error translation)
├── components/
│   ├── ui/                 # 15 Ui* controls + 2 settings helpers
│   ├── chat/               # AppRail / GroupPane / ConvSidebar / ConversationRow / MessagePane / MessageRow /
│   │                       # MessageComposer / DetailPanel / PluginDrawer / FavoriteDrawer / NotificationDrawer /
│   │                       # AnnouncementDialog / VoiceMessage / VideoPlayer / MergeForwardCard / ProfileCard /
│   │                       # AddFriendDialog / UploadProgressStack / E2EEPanel / AgentManagerDialog / AgentApprovalDialog
│   ├── common/             # AuthScene / AvatarBadge / QuickPrefs / AppBackgroundPicker / PaneResizer /
│   │                       # ContextMenu / ImageLightbox / TdConfig
│   ├── call/               # CallOverlay + logic.ts (WebRTC one-to-one calls)
│   ├── admin/              # OwnerTransferPanel
│   └── declarative/        # declarative UI whitelist renderer (22 components incl. markdown parser) + plugin panel
├── types/proto.ts          # WS frames / business entities / UI description contracts
├── views/                  # auth / settings / chat / legal / admin
├── router/index.ts         # routes + login / site-admin guards
└── assets/main.css         # helper tokens --mc-* + utilities + motion keyframes
```

## Implemented (frontend)

- **Four-column layout**: icon rail → filter pane → conversation/contact list → chat + detail panel; the three panes are resizable, double-click a divider to toggle docked / drawer.
- **Messages**: text / image / audio / video / sticker; reply, @mention, single forward, merged forward (`chatcard` snapshot bubble, ≤20 messages), edit (5 min), recall (limit configured server-side), emoji reactions (**on by default**), favorites, delete-for-me, report, search.
- **Conversations**: pin / mute / archive / remove / clear; drafts; `lastMessageType` drives placeholder previews; offline catch-up merges pages once using the server cursor.
- **Groups**: announcement, files, avatar, admins, per-member mute, mute-all, invite links, invite friends, kick, transfer ownership.
- **Realtime**: heartbeat + full-jitter exponential-backoff reconnect; `resync()` after reconnect; direct-chat delivered/read; multi-device read sync; `user_change` live nickname/avatar sync; `e2ee_state` syncs E2EE toggle; **one-to-one voice/video calls** (WebRTC `CallOverlay` + server signaling).
- **E2EE**: set passphrase, cross-device restore, toggle and redistribute keys to new members; on-device Agent envelope; ciphertext shows placeholders in bubbles/previews/favorites.
- **Agent**: selector, streaming bubble (deduplicated/replayed by `(runId, seq)`), stop button, tool approval card, Agent manager/binding dialog, market deep-link prefill, on-device Agent (experimental).
- **Account security**: 2FA (TOTP / email / recovery codes), login device list & per-device sign-out, QR login confirmation, SSO callback, maintenance page, site-wide announcement dialog, desktop notifications, PWA, zh/en, light/dark themes.
- **Experience**: unread tab title, pre-upload image compression, 16:9 inline video, login-page effects, app-wide page background, resizable layout.
- **Plugins**: sandbox iframe + declarative UI (22 components) + permission list + TypeScript (server-side transpile) + custom message renderers / side panels / full pages / context-menu actions / file upload.

## i18n & theme

**Language**: `src/i18n/`, following the browser by default (`zh` prefix → Chinese, otherwise English); the choice is written to `localStorage.mc_lang`.
When adding copy, add the key to both `zh-CN.ts` and `en-US.ts`; Chinese errors returned by the server are mapped to English by message in `errors.ts` (unknown messages pass through).

**Theme**: `src/stores/prefs.ts` drives project-owned `--td-*` tokens (`src/assets/tokens.css`) through `:root[theme-mode="dark"|"light"]`; Naive UI switches language/theme in sync via `components/common/NaiveConfig.vue`, with three states (follow system / light / dark) persisted in `localStorage.mc_theme`.
An inline script in `index.html` applies the theme before styles take effect, avoiding a white flash on dark first paint.

Custom colors always go through tokens: `--td-*` or the `--mc-*` tokens in `assets/main.css` (font size / radius / duration / easing / shadow / material); never hard-code color values.

## Settings page

`/settings` allows only appearance changes when signed out; account and other sections require login.

- **Appearance**: language, theme, app-wide page background (preset / custom color / local image + grid / dots / stripes)
- **Account → Profile / Sessions / 2FA**: nickname, email (changing it requires a verification code), per-device login sessions and revocation, TOTP/email 2FA and recovery codes, sign out / sign out all devices
- **Layout**: widths of the three panes, docked / drawer, reset to defaults
- **Plugins**: upload / URL install / enable / disable / uninstall (returns to the chat page with `?panel=plugins` to open the panel)
- **Notifications**: desktop notifications, Web Push (requires VAPID on the server)
- **Local cache**: Cache Storage usage and one-click clear (keeps login & preferences)
- **Site admin** (only `isAdmin`): go to `/admin`
- **About**: current build version

Preferences live in `localStorage` (`mc_lang` / `mc_theme` / `mc_layout` / `mc_scene_*` / `mc_app_*`) and only affect this browser.

## Login-page background

Login / forgot-password share `components/common/AuthScene.vue` (mounted by `AuthView` / `ForgotView`; the legal page only has `QuickPrefs`, with no background layer):

- **Base color**: defaults to `#123a5c`, driven by `--mc-scene-color`
- **Effects**: `aurora` glow (default) / `waves` / `grid` / `none` (solid color)
- **Visitor-selectable**: 6 presets + a custom color picker + 4 effects + reset to defaults; preferences stored in `localStorage`
- **Accessibility / performance**: animation stops under `prefers-reduced-motion`; only `transform` / `opacity` are animated (the grid uses `background-position`)

## Design conventions

- **UnoCSS + in-house `Ui*` first**; the remaining auth/forgot forms, admin tables and plugin declarative nodes use Naive UI (`NaiveConfig.vue` provides theme and locale), and icons come from the local SVG set `components/ui/icons.ts`. Plugin UI must use declarative whitelisted components.
- Message content uses `{{ }}` text interpolation (auto-escaped by Vue); no `v-html` anywhere in the project.
- Numbers (time, unread, counts) use `tabular-nums`.
- Motion is feedback only (hover / focus / state change), uses `--mc-dur-*` / `--mc-ease-*`, animates `transform` / `opacity`, and respects `prefers-reduced-motion`.
- **UnoCSS `/alpha` does not work on CSS variables**: use the predefined `*-soft` / `*-line` steps.
- **In-house buttons need `border-none`**: the browser default border becomes a white ring in dark mode.
- **Do not pass layout classes through multi-root components**: drawer positioning/z-index belongs to the parent container (a multi-root component does not receive the parent's class).
- **Never add `loading="lazy"` to message images**: `DynamicScroller` measures heights and the image would never load.
- `MessagePane`'s `min-item-size` (currently 88) is close to the real row height; changing bubble padding / meta requires adjusting it in sync.

## Testing status

The frontend uses **Vitest** (`npm test` → `vitest run --pool=forks`; forks is required under Node 26). There are 26 spec files covering E2EE crypto & on-device Agent envelopes, conversation ordering/backfill, message rules/virtual-list item reuse/merge-forward/plugin market, plugin sandbox/permissions/UI description validation, network layer/reconnect/safe redirect, formatting/download/local cache/overlay controls/call logic/deep-link parsing.

Quality gates: `npm run type-check` + `npx oxlint . && npx eslint .` + `npm test` + `npm run build`. Add a spec when fixing a bug or adding a feature, and keep `zh-CN.ts` / `en-US.ts` keys in sync.
