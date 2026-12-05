# RESTful API conventions

> Applies to every `/api/*` HTTP endpoint. State changes should be expressed as **resources + standard methods**; action paths remain only as short-lived compatibility aliases.
> Authoritative fields still live in [Backend API spec](api-spec.md); this page governs naming, methods, status codes and deprecation.

## 1. Baseline

| Item | Convention |
|---|---|
| Resource name | lowercase plural: `users`, `invites`, `plugins`, `announcements`, `password-resets` |
| Hierarchy | subresources in the path: `/admin/users/{id}/ban`, `/admin/plugins/{name}/installations` |
| Methods | `GET` read, `POST` create, `PUT` replace/idempotent set, `PATCH` partial update, `DELETE` remove |
| Idempotency | `GET` / `PUT` / `DELETE` must be idempotent; `POST` may not be |
| Status | 200 read/update, 201 create (+`Location`), 204 delete, 400 input, 401 auth, 403 forbidden, 404 missing, 409 conflict, 422 business rule, 429 rate limit, 500 unexpected |
| Errors | `{"error":"message"}` only; no internal error text |
| Pagination | `?page=&pageSize=`, response `{items\|users\|plugins\|audits,total,page,pageSize}`; max 100 |
| Filters | query params (`?role=&status=&kw=`), never action paths |
| Compatibility | add new endpoint first, mark old deprecated; keep at least one MINOR cycle; breaking removal goes through `GET /api/client/version` negotiation |

## 2. Migrated admin resources

| Operation | Canonical | Deprecated |
|---|---|---|
| Partial user update | `PATCH /api/admin/users/{id}` `{nickname?,email?}` | `PUT /api/admin/users/{id}` |
| Set ban | `PUT /api/admin/users/{id}/ban` `{days,reason?}` | `POST /api/admin/users/{id}/ban` |
| Clear ban | `DELETE /api/admin/users/{id}/ban` | `POST /api/admin/users/{id}/unban` |
| Set role | `PUT /api/admin/users/{id}/role` `{role:"admin"\|"user"}` | `POST /api/admin/users/{id}/role` |
| Disconnect sessions | `DELETE /api/admin/users/{id}/sessions` | `POST /api/admin/users/{id}/kick` |
| Create password reset | `POST /api/admin/users/{id}/password-resets` | `POST /api/admin/users/{id}/reset-password` |
| Toggle plugin globally | `PATCH /api/admin/plugins/{name}` `{disabled}` | `POST /api/admin/plugins/global-disable` |
| Purge installations | `DELETE /api/admin/plugins/{name}/installations` `{userId?}` | `POST /api/admin/plugins/purge` |
| Enable/disable invite | `PATCH /api/admin/invites/{id}` `{disabled}` | `POST /api/admin/invites/{id}/disable` |
| Publish announcement | `POST /api/admin/announcements` `{content}` | `POST /api/admin/announce` |

Behavior, permissions, error copy and response fields are identical to the old endpoints; only method + path semantics change.

## 3. Semantics

- **Ban is a user subresource**: `PUT` sets the state (`days=0` permanent), `DELETE` clears it; repeats are idempotent.
- **Role is a user subresource**: `PUT` replaces it; owner only; cannot change self or the owner.
- **Sessions are not profile data**: `DELETE .../sessions` disconnects only; it does not change ban or role.
- **Password reset is resource creation**: `POST .../password-resets` returns a fresh `{newPassword}`; not `PUT password`, which would make plaintext replaceable/cacheable.
- **Plugin name is a path parameter**: `{name}` is 1-30 chars; installations are a plugin subresource.
- **Announcement is resource creation**: `POST /admin/announcements` writes the system conversation; `/announce` is only an alias.

## 4. Deliberate exceptions

| Endpoint | Why |
|---|---|
| `POST /auth/login` / `register` / `forgot` / `reset` | auth actions, not resource CRUD |
| `POST /auth/2fa/verify` / `email-code` | one-time ticket verification, no stable resource id |
| `POST /auth/sso/exchange` / `qr/status` | ticket exchange/polling, lifecycle bound to the ticket |
| `GET /ws` | connection upgrade, not a resource |
| Plugin runtime / `/api/ext/...` | plugin ABI, not governed by core REST conventions |

## 5. Checklist for new endpoints

1. Is the path a plural noun? (`/ban` as a subresource noun is acceptable; `/doBan` is not.)
2. Does the method match the semantics? Use `PATCH`/`PUT` for updates, `DELETE` for removal, never `POST /xxx/delete`.
3. Is it idempotent? Repeating must not create duplicates or extra side effects.
4. Are status codes accurate? 201 create, 204 delete, 409 conflict, 422 business rule.
5. Is the old endpoint kept and marked deprecated? Are `backend/后端需求规格.md`, `API文档.md` and contracts updated?
6. Is there a route-existence test or handler unit test?

## 6. Next batches

- Conversations/members: `PUT|DELETE /conversations/{id}/members/{userId}`, `PATCH /conversations/{id}/members/{userId}` (role/mute).
- Ownership transfer: `POST /admin/ownership-transfers`, `PATCH /admin/ownership-transfers/{id}`.
- Ops: `DELETE /admin/storage/orphans`, `POST /admin/backups` (already create semantics).
- Online update: `POST /admin/update-jobs` (replacing `/update/start`).
- Keep old aliases until client `minVersion` is raised.