# ModernChat Web

ModernChat frontend (Vue 3 + Vite + TypeScript + Pinia + Vue Router + UnoCSS + in-house `Ui*` controls).

Positioning, plugin development and upgrade deployment are in the root [README](../README.md); the full design is in [docs/architecture/设计文档.md](../docs/architecture/设计文档.md); API fields are in [docs/backend/后端需求规格.md](../docs/backend/后端需求规格.md); frontend structure/interaction conventions are in [docs/frontend/前端技术方案.md](../docs/frontend/前端技术方案.md).

> The frontend needs the backend on `:8080` to log in and exchange messages (Vite proxies `/api`, `/uploads` and `/ws`).

## Commands

```sh
npm install          # install dependencies
npm run dev          # dev server :5173 (/api, /uploads, /ws proxied to :8080)
npm run build        # type-check + production build (dist/) + .gz/.br
npm run type-check   # vue-tsc only
npm test             # Vitest unit tests (vitest run --pool=forks; forks is required under Node 26)
npm run test:e2e     # Playwright smoke (e2e/, all /api stubbed, no backend needed)
npm run check:contracts   # cross-client contract schema frame-by-frame check (ajv)
npm run lint         # oxlint + eslint (with --fix; rewrites sources)
npm run format       # prettier for src/
```

> ⚠️ Both `lint` sub-scripts (`lint:oxlint` / `lint:eslint`) pass `--fix` and **rewrite source files**.
> To check without modifying, use `npx oxlint .` / `npx eslint .` (without `--fix`).

## Structure

```text
src/
├── main.ts                 # app assembly: pinia / i18n / router + dependency injection (upload deps / http client identity); no component-library plugin
├── App.vue                 # root: RouterView + global styles + unread badge
├── core/                   # kernel: transport primitives only; no business logic, crypto libraries or browser-only APIs
│   ├── network/            # http.ts (Bearer injection, error normalization, 401 clears token, injected client identity) /
│   │                       # ws.ts (connect/heartbeat/full-jitter reconnect/handshake timeout) / uuid.ts / safeRedirect.ts
│   └── message/            # envelope (enc1./enc2. detection) + agentEnvelope (on-device Agent JSON)
├── api/                    # interface layer: depends only on core/ and types/, app capabilities injected
│   ├── {auth,user,chat,agent,plugin,admin,site}.ts  # domain REST use-cases (barrel: @/api)
│   ├── upload/             # task / xhr / retry / presign / env / deps / tracked
│   └── types.ts / paths.ts / index.ts
├── lib/                    # app-wide infrastructure (must not depend on stores/components)
│   ├── clientIdentity.ts   # UA parsing / device ID / version (injected into http by main.ts, shared with WS handshake)
│   ├── notice.ts           # narrow toast interface (stores/composables use it; main.ts registers the implementation)
│   ├── messageRules.ts     # pure message rules (recall window / @ members / media types / call counterpart id)
│   └── storage/            # idb.ts + boundedCache.ts
├── optional/               # optional layer: dynamic import() only
│   ├── e2ee/               # X25519 identity, conversation key wrapping, AES-GCM envelope, bytes.ts
│   └── agent/              # ondevice/ (built-in browser model adapter) + preset.ts (market deep link)
├── i18n/                   # index.ts / zh-CN.ts / en-US.ts / errors.ts (Chinese errors → English)
├── features/               # business module boundaries (chat / contacts / settings, each has README)
├── stores/
│   ├── auth.ts / ws.ts / conversations.ts (+ conversations/{indexing,drafts,members}) / messageCache.ts
│   ├── friends.ts / favorites.ts / plugins.ts / prefs.ts / layout.ts / site.ts / e2ee.ts / agents.ts / badge.ts
│   ├── callLauncher.ts     # call start orchestration (direct / group)
│   ├── groupCall.ts        # group voice call state (member snapshot, join / leave / relay switch)
│   └── videoAutoLoad.ts    # video auto-load policy
├── composables/
│   ├── useWebSocket.ts / usePluginHost.ts / plugin/ / pluginHostLazy.ts
│   ├── notifications.ts / announcement.ts / localCache.ts / uploadCache.ts / useUploadCacheUrl.ts
│   ├── videoPoster.ts / videoPosterCache.ts / videoPreview.ts / videoMetaQueue.ts
│   ├── videoMemoryGuard.ts / singleVideoPlayback.ts / useCallWindowTarget.ts / useFloatingWindow.ts
│   ├── format.ts / clipboard.ts / download.ts / useMediaQuery.ts / useOverlay.ts / useAppI18n.ts
├── components/
│   ├── ui/                 # 18 in-house Ui* controls + SettingsRow / SettingsSegmented (no third-party UI library)
│   ├── chat/               # AppRail / GroupPane / ConvSidebar / ConversationRow / MessagePane / MessageRow / MessageComposer /
│   │                       # DetailPanel / PluginDrawer / FavoriteDrawer / NotificationDrawer / AnnouncementDialog / VoiceMessage /
│   │                       # VideoPlayer / VideoThumb / MergeForwardCard / ProfileCard / AddFriendDialog / UploadProgressStack /
│   │                       # E2EEPanel / AgentManagerDialog / AgentApprovalDialog + displayItems / mergeCard / plugin* / voiceWaveform / video*
│   ├── common/             # AuthScene / AvatarBadge / QuickPrefs / AppBackgroundPicker / PaneResizer / ContextMenu / ImageLightbox / VideoLightbox
│   ├── call/               # CallOverlay / GroupCallOverlay / logic.ts / quality.ts / sfu.ts
│   ├── admin/              # OwnerTransferPanel.vue
│   └── declarative/        # declarative-UI whitelist renderer (22 components incl. markdown) + plugin panels
├── types/proto.ts          # WS frames / business entities / UI description contracts (shared with backend)
├── views/                  # auth (login/register/recovery/QR confirm/SSO callback/maintenance) / chat (ChatLayout/Join/PluginPage/ServerPluginPage) /
│                           # settings / legal / admin (AdminView + panels incl. AdminCallPanel call management)
├── router/index.ts         # routes + login/admin guards
└── assets/                 # tokens.css (--td-* tokens) + main.css (--mc-* helper tokens/utilities/keyframes) + grid.css
```

## Implemented Capabilities (frontend)

- **Four-pane layout**: icon rail → group pane → conversation/contact list → chat area + detail panel; all three panes are resizable and toggle between docked / drawer via double-click.
- **Messages**: text / image / voice / video / stickers; quoted replies, @ mentions, single forwarding, merged forwarding (`chatcard` snapshot card, ≤20 messages), editing within 5 minutes, recall (window configured by the admin), emoji reactions (enabled by default), favorites, delete-for-self, reporting, search.
- **Conversations**: pin / mute / archive / delete / clear; draft retention; placeholder text driven by `lastMessageType`; offline catch-up merged once by server cursor; after entering a conversation or reconnecting it calls `GET /api/conversations/:id/read-cursors` to backfill multi-device read state.
- **Groups**: announcements, files, group avatar, admins, member mute, mute-all, invite links, inviting friends, kick, ownership transfer.
- **Realtime**: heartbeat + full-jitter exponential reconnect; `resync()` after disconnect; direct-chat delivered / read; multi-device read sync; live `user_change` nickname/avatar sync; `e2ee_state` sync.
- **Realtime calls**: one-to-one voice/video and group voice calls (mesh) with TURN relay, forced relay, SFU relay with retry/diagnostics, screen sharing, voice ↔ video switching, three video quality tiers with network adaptation, call window (drag / resize / picture-in-picture), connection route and call-record cards (redial from caller side), per-media monthly call quotas and reminders.
- **End-to-end encryption**: server-escrowed per-conversation keys (`enc2.` versioned, `enc1.` compatible); no passphrase needed across devices or membership changes; disabling and rotation follow conversation permissions; ciphertext placeholders in bubbles / previews / favorites; browser on-device Agent envelope.
- **Agent**: selector, streaming bubbles (dedup by `(runId, seq)`, replay on reconnect), stop button, tool approval cards, Agent management/binding dialog, market deep-link prefill, on-device Agent (experimental).
- **Account security**: 2FA (TOTP / email / recovery codes), login device list with per-device revoke, QR login confirm, SSO callback, maintenance page, global announcement dialog, desktop notifications, PWA, zh/en, light/dark themes.
- **Experience**: tab unread title, pre-upload image compression, 16:9 inline video playback (poster cache / on-demand auto-load), login background effects, app-wide background, resizable layout.
- **Plugins**: sandboxed iframe + declarative UI (22 components) + permission list + TypeScript (server-side transpile) + custom message renderers / side panels / full pages / context actions / file upload.

## i18n and Theme

**Language**: `src/i18n/`, follows the browser language by default (`zh*` → Chinese, otherwise English), selection stored in `localStorage.mc_lang`.
New copy must be added to both `zh-CN.ts` and `en-US.ts`; server Chinese errors are mapped to English in `errors.ts` (unknown messages pass through).

**Theme**: `src/stores/prefs.ts` drives project-owned `--td-*` tokens (`src/assets/tokens.css`) via `:root[theme-mode="dark"|"light"]`; every control reads the same variables. Three states: follow system / light / dark, persisted in `localStorage.mc_theme`. There is **no third-party UI library** (TDesign removed 2026-12-19, Naive UI removed 2026-12-27).
An inline script in `index.html` sets the theme before styles apply, avoiding a white flash in dark mode.

Custom colors must go through tokens: `--td-*` or `--mc-*` in `assets/main.css` (font sizes / radii / durations / easings / shadows / surfaces). Do not hard-code colors; run `node scripts/audit-tokens.mjs` after changes.

## Settings Page

`/settings` is public for appearance only; account and other sections require login.

- **Appearance**: language, theme, app-wide page background (preset color / custom color / local image + grid / dots / stripes)
- **Account → profile / login devices / 2FA**: nickname, email (rebinding requires a code), device sessions with per-device revoke, TOTP / email 2FA and recovery codes, logout / logout all devices
- **Layout**: pane widths, docked / drawer, restore defaults
- **Calls**: call-window preference (in-page / standalone window); a "Remaining time" section showing voice/video call remaining and used time ("Unlimited" when unlimited)
- **Plugins**: upload / URL install / enable-disable / uninstall (returns to `/chat?panel=plugins` to open the panel)
- **Notifications**: desktop notifications, Web Push (requires backend VAPID)
- **Local cache**: Cache Storage usage and one-click clear (keeps login and preferences)
- **Admin** (only `isAdmin`): jump to `/admin`
- **About**: current build version

Preferences live in `localStorage` (`mc_lang` / `mc_theme` / `mc_layout` / `mc_scene_*` / `mc_app_*` / call-window preference), local to this browser only.

## Login Page Background

Login / forgot-password share `components/common/AuthScene.vue` (`AuthView` / `ForgotView` mount it; legal pages only mount `QuickPrefs` without a background):

- **Base color**: default `#123a5c`, driven by `--mc-scene-color`
- **Effects**: `aurora` (default) / `waves` / `grid` / `none`
- **Visitor choice**: 6 presets + custom color picker + 4 effects + reset to default, stored in `localStorage`
- **Accessibility / performance**: stops animations under `prefers-reduced-motion`; only animates `transform` / `opacity` (grid uses `background-position`)

## Design Conventions

- **UI is fully UnoCSS + in-house `Ui*` controls** (18 `Ui*` + 2 settings helper components), **no third-party UI library**; icons are the local SVG set `components/ui/icons.ts`. Plugin UI always uses declarative whitelist components.
- Message bodies use `{{ }}` interpolation (Vue escapes automatically); no `v-html` anywhere.
- Numbers (time, unread counts, counters) use `tabular-nums`.
- Motion is feedback only (hover / focus / switch), always via `--mc-dur-*` / `--mc-ease-*`, only animating `transform` / `opacity`, and respecting `prefers-reduced-motion`.
- **UnoCSS `/alpha` does not work on CSS variables**: use the `*-soft` / `*-line` presets for tints.
- **In-house buttons need `border-none`**: browser default borders become white rings in dark mode.
- **Layout classes must not pass through multi-root components**: drawer positioning / z-index belongs to the parent container (multi-root components do not receive parent classes).
- **Images must not use `loading="lazy"`**: `DynamicScroller` measures height; lazy images never load.
- `MessagePane` `min-item-size` (currently 88) is close to the real row height; update it when changing bubble padding / meta.
- Layer gate: `node scripts/check-layers.mjs` (`core/` may only import core/types/third-party; `api/` only api/core/types/third-party; `lib/` only lib/core/types/third-party; `optional/` may only be dynamically imported, with `stores/e2ee.ts` as the single static exemption).

## Testing Status

The frontend uses **Vitest** (`npm test` → `vitest run --pool=forks`; forks are required under Node 26). Currently **53 spec files / 553 tests**, covering: E2EE crypto and on-device Agent envelope, conversation ordering and backfill, message rules / virtual list item reuse / merge cards / plugin market, plugin sandbox / permissions / UI description validation, network layer / reconnect / safe redirect, formatting / download / local cache / overlay controls, call logic and quality tiers / group calls, video and voice logic (poster, auto-load, single-video playback, memory guard) / deep-link parsing / i18n key parity.

Browser smoke: `npm run test:e2e` (Playwright, `e2e/smoke.spec.ts`, `/api` stubbed with `page.route`, no backend or MySQL).

Quality gate: `npm run type-check` + `npx oxlint . && npx eslint .` + `npm test` + `npm run check:contracts` + `npm run build` + root `node scripts/check-layers.mjs`. Add specs for new features or fixes, and keep `zh-CN.ts` / `en-US.ts` keys in sync (`node website/scripts/check-i18n.mjs` has the same idea).
