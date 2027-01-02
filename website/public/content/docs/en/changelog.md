# Changelog

This file records the important changes of ModernChat. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), versioning follows [Semantic Versioning](https://semver.org/).

Released versions keep only a summary (categories + headline items) and an archive link; full per-version records live in [docs/changelog/README.md](docs/changelog/README.md) (Chinese) and `docs/changelog/en/` (English). `[Unreleased]` keeps the full entries and is archived on release.

> The project is currently in the `0.x` stage; in `0.MINOR.PATCH`, an increment of MINOR indicates potentially incompatible changes.

---

## [Unreleased]

### Performance

- **AI PR Review upgraded to Gatekeeper 0.9.5**: three-state critical verification, PR-level observations, slimmer comments and GitHub inline comments
  - **Workflow upgrade**: `ai-review.yml` pins 0.9.4 → 0.9.5 (wheelhouse key / download / install), with `cache-warm.yml` synced; this repo keeps `GATEKEEPER_FILE_CONTEXT=0`, so the verifier's target-file full text is only injected when file context is enabled and otherwise it verifies from the diff excerpt alone
  - **Three-state verification**: `confirmed` / `denied` / `insufficient_evidence` — only a `denied` vote downgrades to warning, while insufficient evidence keeps the critical marked as pending confirmation; vote counts and reasons go into `verify_status` / `verify_notes` (collapsible) instead of the finding body; convergence (out-of-scope / low-evidence / duplicates) now runs before verification, and `evidence` is checked per file
  - **PR-level observations**: process / convention notes are emitted as `scope=pr` in their own section instead of being pinned to random file lines, and do not affect risk or blocking
  - **Slimmer comments & inline comments**: metadata line (version / model / degraded stages), passing deterministic scans merged into one line, collapsible ignore list, no comment when nothing changed; on GitHub line-anchored critical / warning findings are also posted as inline review comments (on by default, ≤10 per round, requires `pull-requests: write`, and replying `gatekeeper ignore gk-xxxxxxxx` inline works), plus a resolved / still-open comparison with the previous review at the end of the main comment; run `gh workflow run cache-warm.yml --ref main` after merge to warm the 0.9.5 wheelhouse
- **Smaller initial load**: the global video preview `VideoPlayer` is now loaded asynchronously on demand, and the post-upload IndexedDB cache (`uploadCache`) is dynamically imported when writing, removing both from first-screen module preloading
- **Chat list & call window rendering**: typing expiry uses its own `typingTick` so it no longer rebuilds `displayItems` or diffs the virtual scroller; dragging/resizing a floating call window batches position updates with `requestAnimationFrame` and flushes synchronously on pointer release before persisting
- **Web Push & background jobs**: multi-subscription push payloads are serialized once per fan-out (both WS and server plugin push); `PushPreview` truncates without converting the full text to `[]rune`; attachment reference collection pages message content by primary-key cursor in batches of 500 instead of loading all bodies at once; `LimiterStore` gains an idempotent `Stop` for its sweep goroutine, and the plugin host only builds a fallback limiter when no shared limiter is injected

### Added

**Docker images published to GitHub Container Registry**: formal and pre-release versions automatically build dual-arch backend images (`ghcr.io/modern-day-team/modern-chat-new`)
- Added `.github/workflows/docker-publish.yml` (`workflow_call` + `workflow_dispatch`): `release.yml` pushes `vX.Y.Z` / `X.Y.Z` / `X.Y` / `latest` / `sha-<short>` after a formal tag, `prerelease.yml` pushes `vX.Y.Z-pre.NNN` / `edge` / `sha-<short>` after each merge-generated pre-release tag; manual runs push only `sha-<short>` (or an explicit release tag) and never override `latest` / `edge`; logs in with `GITHUB_TOKEN`, no extra secret; attempts to make the package public after pushing (warns only on failure)
- `server/Dockerfile` supports multi-arch builds: the build stage is pinned to `$BUILDPLATFORM` and cross-compiles with `TARGETOS` / `TARGETARCH`, so arm64 no longer compiles under QEMU emulation; the image still contains only the backend, runs as non-root and listens on 8080
- README / Ops Manual / Pre-release docs document GHCR pulls and tag rules; after the first publish make sure the package visibility is Public (the workflow tries to set it automatically; set it manually once if the token lacks permission)
- In pre-release runs triggered by `workflow_run`, GitHub Actions cache export may lack write scope (`cache write denied: token has no writable scopes`); `cache-to` now sets `ignore-error=true` so a cache save failure no longer blocks the image push (the image is still pushed)

**Showcase site updated to v0.19.0 with a new desktop-client download page at `/download/`**
- Home page rewrite: a "Download desktop app" entry in the hero; a "What's new in v0.19.0" section (voice / video calls, call admin panel, E2EE v2, desktop client V0.2.0, read-cursor endpoint, login and plugin hardening — 6 cards); capabilities regrouped into 3 groups of 4, adding voice / video calls, end-to-end encryption, the plugin system and the desktop client
- New `/download` (`/download/`) page: matches the visitor's OS (Windows setup / macOS disk image / Linux AppImage) and architecture (x86_64 / arm64) and shows "Download for {OS}"; before downloading it probes direct GitHub and acceleration mirrors (`gh-proxy.com`, `ghproxy.net`) in parallel, picks the fastest route by time-to-first-byte and starts the download, with direct / mirror / release-page fallbacks and a table of all 12 installers
- Installers come from the `V0.2.0` release of `Modern-chat-new-Desktop`; unsupported systems (phones, tablets, …) only see "View on the release page →" pointing at the GitHub release
- Navigation, footer and home page link to the download page; the page has its own title and description and uses design tokens only

**One-click installer and rewritten docs for the voice / video call servers**: TURN / SFU / voice-gw are now installed from GitHub Release binaries - coturn is no longer installed via apt
- `TURN_and_SFU_servers` releases now ship `turnserver-linux-amd64/arm64` (coturn 4.6.1 built from source with the OpenSSL 3 patch, static link preferred) alongside `sfu-ws-linux-*` and `voice-gw.pyz` in `v1.0.3`
- Added Chinese / English one-click scripts `scripts/install-call-server.sh` / `scripts/install-call-server.en.sh`: detect the public IP -> speed-test GitHub and apt mirrors and pick the fastest -> ask for configuration (optional domains; abort with a clear message when DNS does not point here, and no CDN; the three shared secrets; ports) -> install base packages -> download and verify SHA-256 (with progress) -> ask and open firewall ports in ufw / firewalld (when declined, remind to open them in the cloud security group at the end) -> install and start coturn / voice-gw / sfu-ws -> with domains install nginx, request Let's Encrypt certificates and write the HTTPS / WSS reverse proxy -> print service status and the values for the admin panel (also written to `/root/mc-call-setup-summary.txt`); `-y` auto-agrees to every prompt
- Rewrote `docs/ops/语音视频通话服务器配置.md` and its English mirror `en/call-servers.md` (embedded Chinese / English scripts, manual deployment, admin configuration table, checklist and troubleshooting); `website/scripts/check-docs-sync.mjs` now verifies that the embedded scripts match the files under `scripts/` byte for byte

### Fixed

**Admin "Call management" reported a network error and stayed empty**: `/api/admin/call/connections` was stuck in a redirect loop by a stale CDN-cached 301
- **Cause**: during the incident where the site was temporarily forced to HTTPS, the CDN fetched a 301 from origin and cached it long-term for `/api/admin/call/connections`; browser polls bounced on that 301 until `ERR_TOO_MANY_REDIRECTS`, the frontend showed "network connection failed" and the list stayed empty
- **Fix**: `adminApi.callConnections` / `callStats` now send a `_=<timestamp>` query parameter on every request (a unique URL per poll, bypassing the CDN cache and avoiding stale lists); when the panel fails to load it now shows "failed to load call connections, click Refresh to retry" instead of "no active call connections"; a path unit test was added

**Docs pages such as the changelog failed to load and returned 404 on refresh**: the panel's "sensitive files" regex blocked the docs mirror
- **Cause**: the site's `location ~* (…|LICENSE|README\.md|CHANGELOG\.md|…)$` rule is case-insensitive and matched the docs mirror (`changelog.md`, `*-readme.md` under `/content/docs/`) as well as the docs route (`/docs/` with the same file names); the docs body is fetched by the SPA via `fetch('content/docs/*.md')`, so the changelog page showed "failed to load the document" and a direct refresh returned 404
- **Fix**: nginx now has `location ^~ /content/docs/` (serves the public mirror as static files, `text/plain; charset=utf-8`) and `location ^~ /docs` (SPA fallback); the `^~` prefix takes precedence over regex locations. `website/README.md`, `docs/ops/运维手册.md` §1.1 and `deploy/nginx.conf.example` document both blocks and why; root-level `CHANGELOG.md` / `README.md` / `LICENSE` / `.env` stay blocked

**Unhandled AbortError rejection when cancelling queued video auto-load size checks**: in `VideoPlayer`, cancelling a queued metadata probe (unmount, page hide, or URL change) rejected `queued.ready` through a `try/finally`-only `prepareAutomatically`, producing browser `unhandledrejection` events; added a `catch` handler plus a `signal.aborted` guard so an aborted player never auto-activates after a late resolve. Also fixed `VideoPlayer.test.ts` mounting multiple apps into one shared container (which cleared sibling DOM on unmount and masked this bug, and asserted more concurrent probes than the concurrency cap of 2 allows)

**On phones the peer's video in a call froze until the page was tapped (then updated one frame and froze again)**: the global "single video playback" guard was pausing call videos too
- **Cause**: `installSingleVideoPlayback()` listens for `play` on any `<video>` and pauses every other playing video on the page; a call has both the local preview and the remote video as `<video>` elements, so every local-preview `play` (including the per-second playback self-heal) paused the remote video, leaving it on its last frame; tapping resumed the remote video, which was paused again by the local preview — one frame per tap
- **Fix**: both call `<video>` elements are marked `data-call-video`; `singleVideoPlayback` neither pauses them when a normal video starts nor pauses other videos when they start; the per-second call heartbeat also resumes the remote video when the browser pauses it; unit tests added

## [0.19.0] - 2027-01-02

### Added

- Group voice calls (mesh): start from a group conversation, member snapshot broadcast on join / leave, everyone switches to relay when any member cannot connect
- Video call quality tiers with adaptive switching: 360P by default, switchable to 720P, 1080P for admins / owner, automatic up / down switching based on the network
- Admin "Call management" tab: live connection details (protocol / port / relay kind) with per-connection and bulk disconnect
- Call server setup docs, media domain whitelist, draggable / resizable / separate-window / screen-sharing call window, and voice ↔ video switching
- Voice / video call minutes limited separately (admin shows "Unlimited"); group voice calls auto-close after 60 s with a single participant and support inviting members
- Video calls via SFU (optional, per-call room token isolation); call record messages and connection route display

### Security

- E2EE escrow key wrapping upgraded to v2 (per-conversation derived KEKs), with smooth master-key ring rotation
- Plugin pipeline hardening and resource bounds: closed resource-limit gaps and a same-origin XSS surface in both plugin hosts, plus orphan KV cleanup on admin force-purge

### Fixed

- Video call local preview stuck on the first frame and choppy video for the peer: local preview playback self-healing; SFU no longer forces a keyframe every 3 s, camera tracks use `contentHint = motion`, 360P cap raised to 800 kbps
- More reliable forced relay: silent retries + SFU server-relay fallback + TURN credential cache; failures show a concrete-reason attribution notice and only pop after all 10 retries fail
- Black remote video, choppy / laggy video calls (continuous RTCP reads, NACK retransmit, keyframe forwarding, low-latency receive, no double audio), off-screen hang-up button on phones, false "no answer" at 60 s after answering
- Call records now store the caller's name (callerName); fixed video call records shown as voice and the wrong name fallback on incoming records
- E2EE messages stuck on "Decrypting…", quoted text showing ciphertext or "cannot be decrypted"
- Logout on refresh in multi-device / multi-tab sessions and first-screen load failures (401 only acts on the current token, with bootstrap retries)
- Desktop client read-cursor endpoint `GET /api/conversations/:id/read-cursors`: backfills "read / sent" state offline
- Voice server connectivity: gateway concurrency blocking and timeouts, bare-hostname forced relay, nginx `Permissions-Policy` camera / microphone permissions
- …17 more items in the full record

### Changed

- Kernel layering cleanup: the upload layer no longer depends on app-layer modules; the `http ↔ upload` circular dependency is gone
- Kernel slimming in four phases: REST use-case registry, upload layer, cache primitives and byte helpers, http transport de-businessified
- Layering decoupling: frontend app-layer reverse dependencies closed; a backend Go package dependency gate was added

### Docs

- Changelog slimmed with per-version archives: the main file keeps full `[Unreleased]` entries and per-version summaries; full records move to `docs/changelog/`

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
