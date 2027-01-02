# Website Runbook

> This page is a concise English guide. The complete, authoritative document is available in Chinese — switch the language toggle at the top right to read the full version.

The `website/` app is the public marketing site, docs reader and plugin market. It is a standalone Vue 3 + Vite app with no component library — all styles are handwritten against `src/styles/tokens.css`.

## Routes

- `/` — landing page (v0.19.0 feature highlights, calls/E2EE/plugins/desktop client)
- `/download` — desktop client download page: OS/arch detection, automatic speed test between direct GitHub and proxy endpoints, direct / proxy / release-page fallbacks and the full installer list
- `/docs/:file?` — docs reader (filterable sidebar, on-page table of contents, heading anchors, code copy)
- `/plugins` — plugin and Agent market (reads `index.json` and `agents.json`)

## Commands

```bash
npm run dev          # :5174
npm run build        # type-check + build + precompression
npm run type-check
npm run lint         # oxlint + eslint, check-only
```

## Keeping docs in sync

Chinese docs are copied from the repository root into `public/content/docs/` by `website/scripts/sync-docs.ps1` (Windows) or `sync-docs.sh` (Unix). The mapping currently covers 26 docs (including `docs/ops/预发行版.md` → `prerelease.md` and `docs/ops/语音视频通话服务器配置.md` → `call-servers.md`). When you add or rename a doc, update **three** places: the source file under `docs/`, both sync-script maps, and the `DOCS` table in `src/views/DocsView.vue`; run `node website/scripts/check-docs-sync.mjs` to verify mappings, Chinese mirrors and dead links. English mirrors under `public/content/docs/en/` need manual updates.

## Docs reader behaviour

Long documents (ops manual, API spec) cannot be read with Ctrl+F alone, so `/docs/:file` does more than render markdown — all inside `DocsView.vue`, no extra dependencies:

- **On-page table of contents**: built from `h2` / `h3` after the body renders, pinned on the right at ≥1360px and highlighted while scrolling (the last active section is kept when no heading sits in the trigger band); narrower screens collapse it into a `<details>` block with its own scrolling. Below 1360px the layout stays two columns.
- **Heading anchors**: stable ids per heading (Chinese characters kept, punctuation folded to `-`, duplicates get a suffix), shown only on hover or keyboard focus, so `/docs/design.md#3-architecture`-style links are shareable. Opening a doc with a hash re-scrolls after the async body lands, because the router's `scrollBehavior` runs before the content exists.
- **Code copy**: a “Copy code” button on every `pre`, using `navigator.clipboard`, with the result mirrored into a `role="status"` region for screen readers; always visible on touch devices.
- **Sidebar filter**: filters by title, description or file name; groups with no match are hidden entirely.

All structural tweaks (ids, table of contents, copy buttons) run on the **already sanitized** DOM via `DOMParser` — never by concatenating HTML strings.

## Keeping the plugin and Agent markets in sync

Do not edit generated copies by hand: run `node scripts/sync-plugins.mjs` to generate `public/content/plugins/` copies, `index.json` and `agents.json` from `plugins/examples/` and `plugins/agents.json` (CI runs `--check`). When registering a new sample plugin, add its copy via the script and add its localized copy to the `PLUGINS` table in `src/views/PluginsView.vue`; names, versions and permissions come from the manifest. The Agent section reads `agents.json` and builds `/app/chat?agent-name=&agent-prompt=` deep links.

## Gotchas

- Never place static assets in a directory with the same name as a route (`/docs`, `/plugins`) — the static server would shadow the SPA route.
- In vue-i18n strings, escape `@`, `|` and `{}` or the page will white-screen at render time.
- Icons are inline SVG (`UiIcon.vue`), never emoji.
- The docs page sits on top of `.mc-container`: give `.doc` only `padding-block`. A `padding` shorthand wipes the container's `padding-inline` gutter and the article touches the screen edge.
