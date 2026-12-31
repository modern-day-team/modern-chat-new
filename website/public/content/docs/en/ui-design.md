# UI Design

> This page is a concise English guide. The complete, authoritative document is available in Chinese — switch the language toggle at the top right to read the full version.

ModernChat's UI follows a single cross-platform design system shared by web, website, desktop, mobile and admin console.

## Design tokens

All colors, type sizes, radii, spacing and motion values are defined as CSS custom properties. Never hardcode hex values in components.

- Colors: brand blue (`#0052D9` light / `#7CB8FF` dark), surface, container, overlay and hairline layers, plus semantic colors (success / warning / danger).
- Type scale: 7 steps. Radii: 4 steps plus pill. Spacing: 4pt grid.
- Motion: use `--mc-dur-*` / `--mc-ease-*` tokens; animate only `transform` and `opacity`, and respect `prefers-reduced-motion`.

## Component feel

Buttons, inputs, dialogs, popovers, tables, pagination and form field shells are all in-house `Ui*` controls; there is **no third-party component library** (TDesign and Naive UI both removed). Self-built buttons must set `border-none` to avoid white rings in dark mode.

## Layout & mobile

Page-level layout uses the shared grid (`grid.css`): 4pt spacing scale, five container widths and only four breakpoints (480 / 768 / 1024 / 1280). Write "below md" as `max-width: 767px` and "from md" as `min-width: 768px` so the two sides are complementary; `max-width: 768px` double-matches the 768px column.

Two extra tokens cover mobile browser chrome, which is not part of the page grid:

- `--mc-safe-top / -right / -bottom / -left` — `env(safe-area-inset-*, 0px)`, requires `viewport-fit=cover`. Applied once on `body`; `position: fixed` overlays (dialogs, drawers, toasts) reference them individually.
- `--mc-rail-w` — the chat icon rail width (56px desktop, 48px below 768px), also used as the `left` offset of left-side drawers.

Viewport heights use `dvh` (`100%` kept as a fallback for older browsers). Form controls are raised to 16px on phones — iOS Safari zooms the page for anything smaller.

## Known constraints

- UnoCSS `/alpha` does not work with CSS variables — use the `-soft` / `-line` token tiers instead.
- Message images must never use `loading="lazy"` (breaks virtual-list height measurement).
- Message bodies use `{{ }}` interpolation; `v-html` is banned project-wide.
- On phones the chat page shows either the conversation list or the message pane, never both; opening a conversation also hides the icon rail to give the message pane full width, and a hidden pane must hide its drag handle as well.

## Acceptance

Check light and dark themes, narrow layouts, focus-visible states and reduced-motion before calling a UI change done. See the Chinese version for the full token table and implementation record.
