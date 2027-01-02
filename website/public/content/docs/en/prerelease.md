# Pre-releases (automatic)

> Scope: version numbers, triggers, number allocation, artifacts, usage and troubleshooting for the GitHub Pre-releases automatically published when a PR is merged into `main`. For the formal release process see the [Ops manual](docs/ops/运维手册.md) and `.github/workflows/release.yml`.

## Purpose

- Every PR merged into `main` automatically publishes a GitHub Pre-release so test environments can verify that merge without waiting for the next formal release.
- Pre-releases are **for testing only**: marked `prerelease=true`, they never write back to `package.json` / `package-lock.json` / `website/src/links.ts` and do not change the latest formal version baseline in `CHANGELOG.md`.
- Update channels: the admin console's "Online update" offers Stable and Beta channels. **Stable** (default), and `scripts/install.sh` with the default `RELEASE_TAG=latest`, only use GitHub `/releases/latest` (the latest formal release); **Beta** (`beta`) picks the highest version among the Release list (latest prerelease vs latest formal release, with a prerelease on the same base considered newer). Auto-update (`AUTO_UPDATE`) follows the selected channel.
- Formal releases are still triggered by pushing a `vX.Y.Z` tag to `.github/workflows/release.yml`; `release.yml` ignores pre-release tags containing `-`.

## Version and artifacts

| Item | Rule |
|---|---|
| Tag | `v<stable version>-pre.<NNN>`, e.g. `v0.16.0261226-pre.000` |
| Stable version | Latest formal entry in `CHANGELOG.md` at the merge commit (`## [x.y.z]`, skipping "Unreleased") |
| Pre-release number | Three digits after `pre.`, starting at `000` and incrementing for the same stable version; once `CHANGELOG.md` is finalized to a new stable version, numbering restarts at `pre.000` |
| Scan scope | Only `refs/tags/v<stable version>-pre.<digits>` count; other suffixes do not participate |
| Assets | `modernchat-<tag>-linux-amd64.tar.gz`, `...-arm64.tar.gz` and their `.sha256` files (same layout as formal releases) |
| Release title | The tag itself (no PR title appended) |
| Release notes | Merge commit, baseline formal version, compare link, install / update commands for test environments (no PR title / author / link) |

Artifacts are built by `scripts/package-release.sh "$TAG"`: frontend dist + backend binary with the tag injected as version + migration SQL + nginx template + update script; the binary version equals the pre-release tag. The same pre-release tag also builds and pushes `linux/amd64` + `linux/arm64` backend images to `ghcr.io/modern-day-team/modern-chat-new` via `.github/workflows/docker-publish.yml` (tags `vX.Y.Z-pre.NNN` / `edge` / `sha-<short>`, never overriding `latest`).

## Triggers

`.github/workflows/prerelease.yml` has three complementary entry points:

| Trigger | Scenario | Behaviour |
|---|---|---|
| `workflow_run` (`AI PR Review` completed) | Auto Merge merges with `GITHUB_TOKEN`, which does not spawn `push` workflows, so this path covers it | Runs only when `conclusion == success`; `resolve` polls the PR until merged (up to 20 minutes); closed-unmerged PRs / timeouts / PRs not found are skipped |
| `push` (`branches: [main]`) | Manual merge or direct push to `main` | Resolves the PR associated with the pushed commit (`pr` is empty if none) and publishes |
| `workflow_dispatch` | Manual backfill / rebuild | Allowed on `main` only (other branches skip); `force=true` rebuilds even if the same tag already exists |

Two jobs:

1. `resolve` (read-only permissions): determines the merge commit SHA (PR `mergeCommit.oid`, falling back to `merge_commit_sha`) and the PR number; the `workflow_run` path polls for up to 20 minutes.
2. `publish` (`contents: write`):
   - **Checkout**: `actions/checkout` uses the constant `ref: main` + `fetch-depth: 0` (avoids CodeQL `actions/untrusted-checkout/critical` when a privileged `workflow_run` job checks out event output directly), then validates the 40-char hex SHA and runs `git checkout --detach "$SHA"` to build the exact merge commit;
   - **Baseline version**: parses the latest formal version from the checked-out `CHANGELOG.md`;
   - **Allocate number and reserve tag**: `git ls-remote --tags origin "refs/tags/v<base>-pre.*"` finds the highest number for the baseline, takes `max+1` formatted as `%03d`, and atomically creates the tag ref via `gh api -X POST repos/<repo>/git/refs`; on a concurrent collision it rescans and retries (up to 8 times); an existing tag pointing at the same merge commit is reused;
   - **Idempotency check**: skips when a Release for the tag already exists with all four assets (unless `workflow_dispatch` with `force=true`);
   - **Version consistency**: `sh scripts/check-version.sh`;
   - **Package and publish**: `scripts/package-release.sh "$TAG"` → `gh release create --prerelease` (or `gh release edit --prerelease` + `gh release upload --clobber` when it already exists).

Concurrency and idempotency:

- `resolve` cancels older runs for the same PR; `publish` is serialized per PR number (or SHA when there is no PR), so duplicate triggers for the same PR do not build in parallel; different PRs run in parallel and atomic tag ref creation guarantees unique numbers.
- Reruns / repeated successful reviews for the same merge commit reuse the same tag; a complete Release is skipped, an incomplete one is rebuilt and its assets overwritten.
- If the build fails after a tag was reserved, the tag stays on the merge commit without a Release; rerunning the same PR reuses it while other PRs keep incrementing (number gaps are expected).

## Permissions and security boundaries

- Workflow top-level permissions are read-only (`contents: read` / `pull-requests: read`); `resolve` explicitly declares read-only; only `publish` gets `contents: write` (to create tag refs and Releases).
- No extra secrets are used, only `GITHUB_TOKEN`; the `workflow_run` path never checks out event output, preventing untrusted code from running in a privileged context.
- `workflow_dispatch` is restricted to `main`; pre-release tags contain `-`, so `release.yml`'s `if: !contains(github.ref_name, '-')` skips them and they can never be treated as formal releases.

## Usage

Install a specific pre-release (test environments):

```bash
RELEASE_TAG=v0.16.0261226-pre.000 bash install.sh
```

Update a release deployment to a specific pre-release:

```bash
./scripts/update.sh v0.16.0261226-pre.000
```

Return to the latest formal release:

```bash
./scripts/update.sh          # no argument uses /releases/latest, formal releases only
```

Manual backfill / forced rebuild (`main` only):

```bash
gh workflow run prerelease.yml --ref main
gh workflow run prerelease.yml --ref main -f force=true
```

`force=true` reuses the tag already allocated to the merge commit, repackages and overwrites the uploaded assets.

## Isolation from formal releases and update channels

| Entry | Selects pre-releases? | Notes |
|---|---|---|
| `install.sh` default `RELEASE_TAG=latest` | No | Queries GitHub `/releases/latest`, which only returns the latest formal release |
| Admin "Online update" Stable channel | No | Same `/releases/latest` source |
| Admin "Online update" Beta channel | Yes | Picks the latest prerelease from `/releases` (prerelease newer than same-base formal release); channel persisted in `DATA_DIR/logs/update-channel` |
| Auto-update (`AUTO_UPDATE`) | Follows channel | Stable never picks prereleases; Beta checks and auto-upgrades to prereleases |
| `scripts/update.sh` without arguments (release mode) | No | Same as above |
| Explicit tag (`RELEASE_TAG=...` / `./scripts/update.sh <tag>`) | Yes | Test environments only |
| `release.yml` formal release | Ignored | Tags containing `-` never enter the formal release job |
| `scripts/check-version.sh` | Ignored | The "latest git tag" notice skips pre-release tags; the baseline stays the latest formal CHANGELOG version |

## Troubleshooting

| Symptom | Checks |
|---|---|
| No pre-release after a merge | Inspect the Actions `Pre-release` run: was `workflow_run` successful, did `resolve` skip (closed PR / timeout / PR not found), did `publish` skip (same tag already complete)? If needed, run `gh workflow run prerelease.yml --ref main` manually |
| Unexpected number | Only `v<current stable>-pre.<digits>` tags count; finalizing `CHANGELOG.md` to a new stable version restarts numbering at `pre.000`; pre-release tags of older stable versions do not affect the new baseline |
| Want to rebuild the same tag | `gh workflow run prerelease.yml --ref main -f force=true` (overwrites the Release and assets of the tag allocated to that commit) |
| Tag reserved but build failed | The tag stays on the merge commit; rerunning the same PR reuses it. To clean up: `gh release delete <tag> --yes --cleanup-tag` (pre-release tags only, never formal ones) |
| Pre-release showing up in formal updates | Check whether it was manually flipped back to `prerelease=false` or configured explicitly; the default `latest` channel only accepts formal releases |
| Pipeline logs | `resolve` prints `解析结果：sha=... pr=...`; `publish`'s "分配预发布编号并预留 tag" step prints `已预留预发布 tag：<tag> → <sha>` or the skip reason |

## Related files

| File | Purpose |
|---|---|
| `.github/workflows/prerelease.yml` | Pre-release pipeline (triggers, resolution, number reservation, packaging, publishing) |
| `scripts/package-release.sh` | Dual-arch package builder (shared by formal and pre-releases) |
| `.github/workflows/release.yml` | Formal release; skips pre-release tags containing `-` |
| `scripts/check-version.sh` | Version consistency check; latest-tag notice ignores pre-release tags |
| `scripts/install.sh` / `scripts/update-release.sh` | Install / update to a specific tag (default `latest` never picks pre-releases) |

## Self-check when editing the workflow

- Validate YAML with `yaml.safe_load` and run `bash -n` on every extracted `run:` block;
- Keep `${{ }}` in `env:` / `with:` / `if:` only, never interpolated directly into shell;
- Keep `actions/checkout` on the constant `ref: main` (never pass event / `needs` output to `ref`) and check out the target commit via validated 40-char SHA `git checkout --detach`;
- Keep top-level / `resolve` permissions read-only; write permission belongs to `publish` only;
- When changing numbering rules, update this document together with `CHANGELOG.md`, README, Git workflow, Ops manual, Ecosystem doc and the website English mirrors.
