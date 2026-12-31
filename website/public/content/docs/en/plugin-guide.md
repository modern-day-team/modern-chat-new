# Plugin Development

> This page is a concise English guide. The complete, authoritative document is available in Chinese — switch the language toggle at the top right to read the full version.

ModernChat runs two kinds of plugins:

- **User plugins** — single-file JavaScript (or TypeScript transpiled by the server), installed per user, sandboxed in an iframe with `srcdoc` and a strict permission allowlist.
- **Server plugins** — admin-installed, either JSON-manifest webhook plugins or WASM modules executed in a restricted WASI sandbox via `wazero`.

## Manifest

Every plugin starts with a JSON comment block declaring `name`, `version`, `description`, `permissions` and `allowedHosts`. Unknown permission names are rejected at install time (HTTP 400). The full permission list lives in the Chinese document and in `server/internal/plugin/manifest.go`.

The plugin manager groups permissions by capability (data reading / sending & writing / interface / network & storage) and flags the high-risk ones (`message:send`, `conv:write`, `ui:host`, `file:upload`, `net`, `ai`); the install/update dialog uses the same grouping. The list can be searched and filtered by status, and a dependency chip jumps to the plugin it requires. Grouping only explains the manifest — it never loosens or tightens the server-side allowlist.

## SDK

The host object injected into user plugins is `api`. Bare `fetch` does not work inside the opaque-origin sandbox — use `api.request` instead. Requests are limited to GET/POST/PUT/PATCH/DELETE with a 1 MB request body, 2 MB response cap and a 15-second timeout. `api.storage` keys are 1-120 characters, each plugin holds at most 500 keys, and keys plus values share a 256 KB quota. A plugin can register at most 50 message renderers, apply at most 64 theme variables per call, and run at most 32 concurrent host calls (128 pending sandbox RPCs). SDK v5 adds conversation write operations, message history, file upload and declarative UI controls (`tabs`, `steps`, `empty`, `loading`, `upload`). A `markdown` component is also available: plugins supply plain Markdown text in `content` and the host parses it safely into rich text (no `v-html`, http(s)-only links, length/block caps), so plugins cannot inject HTML or scripts.

## Server plugins

Server plugin routes under `/api/ext/*` and `/api/ext-public/*` only emit JSON or `text/plain` responses with `X-Content-Type-Options: nosniff`; upstream or WASM responses declaring `text/html` or `image/svg+xml` are never passed through as executable documents. Non-JSON request bodies sent to WASM handlers are encoded as a JSON string in the stdin envelope's `body`. Duplicate `pages.id`, `routes(method+path)` and `jobs.name` declarations are rejected, and admin force-purge removes the plugin's `plugin_user_data` rows in the same transaction.

## Events

Plugins can subscribe to `message:new`, `message:recall` and `presence` (user plugins) or `message:new` webhooks (server plugins). Note the payload shape of `message:new` differs between the browser host and the server runtime.

## Examples

See `plugins/examples/` for user plugins (weather, dice, word-count, conv-stats, search-kit, page-kit, ai-chat, power-kit, markdown) and `plugins/server-examples/` for WASM plugins (host-kit, qr-kit). The website plugin market offers downloadable copies.
