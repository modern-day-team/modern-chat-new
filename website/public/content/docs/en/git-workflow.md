# Git Development & Commit Rules

This document is the baseline for every repository in the ModernChat project group. The core repo (`Modernchat-new`) ships from `main` only; SSO / Hub / mobile / desktop components can run standalone or join the core. When they join, the core repo's interfaces, protocols and docs are the source of truth.

> Gitee references in historical docs are background only. The old Gitee repositories are closed; **GitHub is the only authoritative remote**.

## 1. Remote, branches & pull requests

- Single remote: `origin` → `https://github.com/modern-day-team/modern-chat-new.git`. Local `main` tracks `origin/main`.
- **`main` is a protected delivery branch: never push to it directly. Work on a short-lived branch, open a Pull Request, pass CI and get review before merging.**
- Before starting, sync the trunk: `git fetch origin` then `git rebase origin/main` (or `git pull --rebase`). Branch from the latest `main`, never from a stale baseline.
- Never force-push `main` or rewrite published history with `reset --hard`. Reverts also go through a PR.

### Branch naming

Use `<type>/<scope>-<short-english-slug>`, lowercase kebab-case, no Chinese or spaces. One branch, one concern, short-lived (one module / one fix).

| Type | Format | Example |
|---|---|---|
| Feature | `feat/<scope>-<slug>` | `feat/web-call-noise-guard` |
| Fix | `fix/<scope>-<slug>` | `fix/server-reset-token-log` |
| Docs | `docs/<slug>` | `docs/git-workflow-rules` |
| Refactor | `refactor/<scope>-<slug>` | `refactor/server-friend-service` |
| Test / chore | `test/<slug>` / `chore/<slug>` | `test/contract-samples` |
| Hotfix | `hotfix/<slug>` | `hotfix/login-500` |

`scope` matches commit messages: `server`, `web`, `website`, `docs`, `plugins`, `scripts`, `deploy`, `contracts`; omit for cross-module work. Put issue numbers in the slug when available (e.g. `fix/server-123-token-log`).

### Pull requests

- Base is always `main`, compare is the topic branch. The PR title becomes the final commit message and follows §3 (Conventional Commits + Chinese description).
- Body must state **motivation / impact**, verification commands and results, linked docs or issues, and whether contracts changed. Docs and code must already be committed on the branch (§4).
- Merge gates: all CI jobs green (`repo` / `server` / `web` / `website`), the Gatekeeper gate passes (no critical findings from AI review), `Merge Authorization` passes, and the branch is rebased onto the latest `main`.
  - Only PRs from **this repository** whose author is in the `DEVELOPERS` project-member list enter AI review and auto-merge. `Merge Authorization` validates `head.repo == this repository` and the author allowlist.
  - Fork / external-author PRs fail `Merge Authorization`, are not reviewed by Gatekeeper, and cannot auto-merge; a required check blocks them from being merged manually too.
  - Native required approvals are 0. Project members' PRs squash-merge automatically after CI + Gatekeeper + Merge Authorization pass; repository admins keep a break-glass bypass.
- Default merge strategy is **Squash Merge** — one clean commit per PR on `main`, with the PR title as the message. Use Rebase Merge only when preserving commit semantics matters, and say why in the PR.
- **AI only develops, pushes the branch, opens the PR and posts self-check results, then stops; it never manually approves or merges.** Merging is done by the repository auto-merge policy: Gatekeeper gate + green CI triggers an automatic Squash; the user still has override control.
- Hotfixes also use a `hotfix/*` branch and an expedited PR — never a direct push to `main`.
- The repository enables `delete_branch_on_merge`, so the remote head branch is deleted automatically after merge; locally run `git switch main && git pull --rebase && git branch -d <branch>`.

### Change size and splitting

- One PR solves one independently verifiable problem; aim for **20 files and 800 effective changed lines** or fewer (effective changes exclude generated copies under `website/public/content/docs/` and `website/public/content/plugins/`, lockfiles and `*.sha256` fingerprints).
- Above **30 files or 1000 effective changed lines**, split into small, independently mergeable PRs. If contracts / migrations / cross-stack coupling genuinely prevent splitting, state the reason, review focus and suggested reading order in the PR body.
- Split by independently mergeable phases or vertical slices (e.g. contracts and docs, backend capability, frontend integration, test hardening); every PR must build and pass tests on its own, keep docs and `CHANGELOG.md` updated, and never merge half-finished contracts or non-runnable states into `main`.
- Mechanical large changes (bulk renames, formatting, dependency upgrades, generated-file refreshes) go in their own PR, separate from features or fixes.

Component repos may have their own PR policy, but unmerged work is not a delivery.

## 2. Development loop

1. Clarify the task and acceptance criteria from the source doc (§4).
2. Branch from the latest `main` (naming in §1); work in small steps — one commit, one concern.
3. Run the checks in §5 so the result runs immediately.
4. Update docs and `CHANGELOG.md` in the **same commit** (§4).
5. Explicit `git add <paths>` → `git commit` → `git push -u origin <branch>` → open a PR to `main`. **AI does this automatically up to PR-ready after each module; merging is handled by the auto-merge policy (Gatekeeper gate + green CI), not by a manual AI merge.**
6. Post self-check results and doc links on the PR; after auto-merge completes, sync local `main` and delete the branch.

If the worktree contains changes unrelated to the current task, add files by explicit path — never `git add -A`.

## 3. Commit messages

Conventional Commits + Chinese description:

```
<type>(<scope>): <中文描述>
```

| type | Use for |
|---|---|
| `feat` | New feature |
| `fix` | Bug fix |
| `docs` | Docs only |
| `refactor` | Behavior-preserving refactor |
| `perf` | Performance |
| `test` | Tests |
| `build` | Build / dependencies |
| `ci` | CI config |
| `chore` | Maintenance |
| `revert` | Revert a commit |

- `scope`: `server`, `web`, `website`, `docs`, `plugins`, `scripts`, `deploy`, `contracts`; omit for cross-module work.
- Breaking changes use `!`, e.g. `feat(api)!: remove legacy token param`, with migration notes in the body.
- Describe what changed in Chinese; avoid `update` / `fix bug`.

Examples:

```
feat(web): 消息图片支持点击查看大图
fix(server): 修复令牌重置链接写入日志
refactor(server): 好友域业务规则归位 service 内核
```

## 4. Docs ship with code

Users read docs, not commit logs. Update the following in the same commit:

| Change | Docs to update |
|---|---|
| Architecture / trade-offs / implementation log | `docs/architecture/设计文档.md` (incl. §13) |
| API fields / validation / errors | `docs/backend/后端需求规格.md` (**docs first, then code**), plus `web/src/types/proto.ts` and `contracts/` golden samples |
| Frontend structure / interaction | `docs/frontend/前端技术方案.md`, `docs/frontend/UI设计方案.md` |
| Env vars / deploy / ops / FAQ | `docs/ops/运维手册.md` |
| User-visible increments | `CHANGELOG.md` `[Unreleased]` |
| Workflow / commit rules / collaboration | This document |

Also:

- After editing Chinese sources under `docs/`, run `website/scripts/sync-docs.ps1` (Windows) or `sync-docs.sh`; the script lists English mirrors needing manual updates. Keep `website/public/content/docs/en/` in sync.
- `website/public/content/docs/` Chinese copies are generated — **never edit by hand**. Adding a doc means touching three places: the `docs/` source, both sync-script maps, and `DocsView.vue`'s `DOCS` + `LINK_MAP` tables.
- Plugin market copies and `index.json` are generated by `node scripts/sync-plugins.mjs` from `plugins/examples/`; CI verifies with `--check`.

## 5. Pre-commit checks

Recommended one-shot script: runs only the check groups related to your changes (group semantics match the CI filter job), aiming for a green first push that collapses the rework loop to one; a warning fires when the PR exceeds 20 files / 800 effective lines (thresholds per the code-review skill list §5).

```
sh scripts/pre-push-check.sh              # baseline origin/main (git fetch origin first)
RACE=1 sh scripts/pre-push-check.sh       # add go test -race (CI parity, slower)
FULL=1 sh scripts/pre-push-check.sh       # additionally run web / website / WASI builds (CI parity, slower)
```

The per-group commands below are the detailed reference for re-running a single group manually:

General:

- `git diff --check` is clean; no `.env`, keys, tokens, logs or build artifacts.
- `AGENTS.md`, `.agent/`, `CODEBUDDY.md` stay local — **never in the remote**.
- For API changes, REST shape / WS frames / status codes / copy are synced per §4.

Backend (`server/`):

```
gofmt -l .
go vet ./...
go test ./...
# with local MySQL: go test -tags integration ./tests/integration/ -count=1
```

Web (`web/`):

```
npm run type-check
npx oxlint . && npx eslint .
npm test
npm run build        # when build output or a release is affected
```

`npm run lint` uses `--fix` and rewrites source; only use the `npx` commands above for checks.

Website (`website/`):

```
npm run type-check
npx oxlint . && npx eslint .
npm run build
```

Version & consistency:

```
sh scripts/check-version.sh
node scripts/sync-plugins.mjs --check
node scripts/check-contracts.mjs --check
powershell -File website/scripts/sync-docs.ps1   # after Chinese docs change
node website/scripts/check-docs-sync.mjs        # verify mappings / mirrors / dead links
powershell -File website/scripts/sync-docs.ps1   # when Chinese docs changed
```

If `web/src/types/proto.ts` or `contracts/` golden samples changed, sync component copies and `.sha256` fingerprints too (see `contracts/README.md`).

## 6. Don'ts

- Never commit credentials, keys, `.env`, `*.log`, `node_modules/`, `dist/`, `dist-release/`.
- Never hand-edit generated website doc copies or plugin market copies.
- Never echo raw underlying English errors to clients; use `{"error": "<中文消息>"}`.
- Never hard-code colors / radii / motion outside design tokens; no `v-html`; no `loading="lazy"` on message images.
- Never push directly to `main`, force-push it, rewrite history, or merge without a PR.
- Never commit AI-local rule files.
- Never add placeholder migration versions with no file (e.g. 0028–0030; those numbers are legacy upgrade-script records).

## 7. Collaboration & releases

- Core interfaces / protocols / docs are the truth. Component changes serve the core but must stay independently deployable: standard REST / WS / JWT / OAuth shapes, data-driven config and credentials, specialization in adapters — no hard coupling.
- Cross-repo contract changes: update `contracts/` golden samples and `web/src/types/proto.ts` first, then component copies and fingerprints, then commit in each repo per this document.
- Version baseline is the latest stable entry in `CHANGELOG.md`; sync `web/package.json`, `website/package.json` (and locks) and `VERSION` in `website/src/links.ts`; verified by `scripts/check-version.sh`.
- Pre-releases: every PR merged into `main` automatically publishes a GitHub Pre-release (`.github/workflows/prerelease.yml`): the tag is `v<latest formal CHANGELOG version>-pre.<NNN>` — the prefix is the stable version and the suffix is `pre.` plus a three-digit pre-release number starting at 000 and incrementing for that stable version (e.g. `v0.16.0261226-pre.000`); the publish job scans existing tags for the same baseline and atomically creates the tag ref to reserve the next number, so concurrent merges never collide and reruns for the same merge commit reuse the tag. It reuses `scripts/package-release.sh` to package dual-arch assets and marks `prerelease=true`; nothing is written back to `package.json` / `links.ts`, and `/releases/latest`, online updates and auto-updates never select it. Because Auto Merge uses `GITHUB_TOKEN` and a merge does not trigger `push` workflows, this workflow relies primarily on `workflow_run` (polling for the PR to merge after AI PR Review completes), with `push main` and `workflow_dispatch` as fallbacks; it is idempotent when the tag already exists with all assets (`workflow_dispatch` with `force` republishes).
- Formal release order: tag `vX.Y.Z` → package → upload GitHub Release assets (requires a logged-in user); `release.yml` ignores pre-release tags containing `-`. On Windows use only PowerShell plus built-in `tar.exe` / `Get-FileHash`, not bash / WSL.

## 8. AI collaboration

- After finishing a module, AI automatically branches from the latest `main`, runs `git add` → `commit` → `push -u origin <branch>` and opens a PR to `main`, without waiting to be told.
- Docs and code land in the same commit; user-visible increments go into `CHANGELOG.md [Unreleased]`.
- Post verification commands/results and doc links on the PR; **AI stops there — never manually approve or merge.** The repository auto-merges after the Gatekeeper gate and CI are green.
- Do not touch unrelated uncommitted changes; add files by explicit path.
- AI-local rule files never enter the remote.
- Reverts also go through a `revert` branch + PR; explain the plan and wait for user confirmation before merging or reverting.
