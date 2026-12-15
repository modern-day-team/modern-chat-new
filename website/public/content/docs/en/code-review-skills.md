# Code review skills

This is the Gatekeeper review baseline, loaded by the workflow via `GATEKEEPER_RULE_FILES` from the base branch.

## 1. Security audit

- Injection: SQL / command / template / log injection; parameterization and escaping.
- SSRF / path traversal: external URLs, file paths and redirects must be controlled.
- Credentials: never commit passwords, tokens, private keys, `.env` or sensitive log fields.
- Authorization: authentication, tenant isolation, privilege escalation, CSRF and CORS.
- Deserialization: untrusted input into JSON / YAML / object deserialization.
- Supply chain: new dependencies, GitHub Actions and Docker images should be version-pinned or digest-pinned.

## 2. Correctness and boundaries

- Nil / null / empty arrays / empty strings.
- Pagination, timeouts, retries, size limits and integer overflow.
- Swallowed errors and the unified Chinese error shape.
- Race conditions, lock granularity, idempotency and duplicate submissions.
- Connections, files, goroutines and timers must be released.

## 3. Contracts and docs

- REST / WS fields, status codes, error codes and frame types must be updated together.
- Database migrations, AutoMigrate, indexes and rollback.
- Feature / config / user-visible changes must update `docs/` and `CHANGELOG.md [Unreleased]` in the same PR.
- `contracts/` golden samples and `web/src/types/proto.ts` must stay in sync.

## 4. Tests and maintainability

- New logic needs unit or regression tests.
- Tests should cover failure paths, boundaries and concurrency.
- Avoid duplication, over-abstraction and inconsistent naming.
- Logs should be diagnosable without leaking sensitive data.

## 5. PR size and splitting

- Target ≤ 20 files and ≤ 800 effective changed lines per PR (excluding generated copies, lockfiles and `*.sha256` fingerprints).
- Above 30 files or 1000 effective changed lines without a stated reason in the PR description that splitting is impossible, report a warning recommending small, independently mergeable PRs; do not classify it as critical.
- When mechanical changes (bulk renames, formatting, dependency upgrades, generated-file refreshes) are mixed with functional changes in one large PR, recommend splitting them.
- Each split PR should build and pass tests on its own, include complete docs and `CHANGELOG.md` updates, and leave no half-finished interfaces or non-runnable states.

## 6. Output

- Report only confirmed findings with file, line, cause and suggestion.
- Do not restate the diff or write vague comments.
- Prioritize security, contracts, migrations and error handling.
