# API overview

Clockwork's REST API lives under `/api/v1`. The web UI uses the same API. Every field, parameter and response is listed under [Endpoints](./endpoints), generated from the OpenAPI document the server serves at `GET /api/v1/openapi.json` (OpenAPI 3.1, no authentication needed).

## Authentication

Every `/api/v1` request needs `Authorization: Bearer <token>`, except `openapi.json`, the [check-in URLs](../guide/check-ins), the sign-in endpoints under `/auth`, and requests with a user's session. The token is either:

- **the admin token** (`CLOCKWORK_ADMIN_TOKEN`): full access, used by the web UI and operators;
- **an application API key** (`cwk_…`): access to that application's own tasks, executions, webhooks and monitors only. Anything else answers `404`. See [Applications and API keys](../guide/applications).

In the web UI, a [signed-in user](../guide/users) has a session cookie instead. It counts only when the request has no `Authorization` header, and only from the UI's own address. A user names one of their applications with `application_id` in every list and create (`422` without it). A role that is too low answers `403 insufficient_role`, and an account waiting for approval `403 account_pending`. Services should use an API key, not a session.

`GET /api/v1/meta` tells a caller who it is (`principal`), along with the server version and the available runners.

## Endpoints at a glance

| Method and path | Purpose |
|---|---|
| `GET /healthz` | Liveness. No auth. |
| `GET /readyz` | Readiness, including the database. No auth. |
| `GET /metrics` | Prometheus metrics. Needs `CLOCKWORK_METRICS_TOKEN` as the bearer token; 404 when it is not set. See [Monitoring](../guide/monitoring). |
| `GET /api/v1/meta` | Server version, available runners, and who the caller is (`principal`). |
| `GET /api/v1/tasks?limit=&cursor=&q=&enabled=&runner=&application_id=` | List tasks, newest first. |
| `POST /api/v1/tasks` | Create a task. |
| `GET /api/v1/tasks/{id}` | Get one task. |
| `PATCH /api/v1/tasks/{id}` | Partial update. Send `"schedule": null` to remove the schedule. |
| `POST /api/v1/tasks/{id}/enable` and `/disable` | Resume or pause a task. |
| `DELETE /api/v1/tasks/{id}` | Delete a task and its history. |
| `POST /api/v1/tasks/{id}/run` | Queue a run now (`202`), even if the task is paused or unscheduled. |
| `GET /api/v1/executions?task_id=&status=&application_id=&since=&until=&limit=&cursor=` | List executions, newest first. `since` and `until` are RFC 3339 times. |
| `GET /api/v1/executions/{id}` | Get one execution. |
| `GET /api/v1/stats?window=24h` | Runs by status, success rate, and average and p95 duration over `1h`, `24h`, `7d` or `30d`. |
| `GET /api/v1/auth/providers`, `POST /api/v1/auth/{provider}/start`, `GET /api/v1/auth/{provider}/callback` | Sign in with Google or GitHub. No auth. |
| `POST /api/v1/auth/logout` | End the caller's session. |
| `GET`, `POST /api/v1/applications` | List applications (a user gets their own), or register one (admin only). |
| `GET`, `PATCH`, `DELETE /api/v1/applications/{id}` | Get, rename, describe, enable/disable or delete an application. Members can get it; the rest is admin only. |
| `GET`, `POST /api/v1/applications/{id}/keys` | List an application's API keys, or create one. Admin and owners. |
| `DELETE /api/v1/applications/{id}/keys/{keyID}` | Revoke a key. Admin and owners. |
| `GET /api/v1/applications/{id}/members` | List members and their roles. Admin and members. |
| `PATCH`, `DELETE /api/v1/applications/{id}/members/{userID}` | Change a member's role, or remove them. Admin and owners; anyone may remove themselves. |
| `GET`, `POST /api/v1/applications/{id}/invitations`, `DELETE …/invitations/{invitationID}` | Invitation links to an application. Admin and owners. |
| `POST /api/v1/invitations/accept` | Accept an invitation. Signed-in users only. |
| `GET /api/v1/users`, `POST /api/v1/users/{id}/approve` and `/reject`, `PATCH`, `DELETE /api/v1/users/{id}` | Manage accounts. Admin only. |
| `GET`, `POST /api/v1/invitations`, `DELETE /api/v1/invitations/{invitationID}` | Invitation links to Clockwork itself. Admin only. |
| `GET`, `POST /api/v1/webhooks` | List or register webhook endpoints. The signing secret is returned once, on create. |
| `GET`, `PATCH`, `DELETE /api/v1/webhooks/{id}` | Get, change (URL, events, enabled) or delete an endpoint. |
| `POST /api/v1/webhooks/{id}/rotate-secret` | Replace the signing secret. |
| `POST /api/v1/webhooks/{id}/test` | Send a `webhook.test` event. |
| `GET /api/v1/webhooks/{id}/deliveries` and `/deliveries/{deliveryID}` | Delivery log, and one delivery with its payload. |
| `POST /api/v1/webhooks/{id}/deliveries/{deliveryID}/redeliver` | Send a delivery again. |
| `GET`, `POST /api/v1/monitors` | List or create [monitors](../guide/check-ins) of jobs that run elsewhere. The check-in URL is returned once, on create. |
| `GET`, `PATCH`, `DELETE /api/v1/monitors/{id}` | Get, change (schedule, grace, enabled) or delete a monitor. |
| `POST /api/v1/monitors/{id}/rotate-token` | Replace the check-in URL. |
| `GET`, `POST /api/v1/monitors/{id}/check-ins` | Check-in history, or check in with a bearer token. |
| `GET`, `POST /api/v1/check-ins/{token}`, `/start`, `/fail` | Check in from the job. No bearer token: the secret token in the path is the credential. |

## Pagination

List endpoints return newest first, `limit` items at a time (default 50, at most 200), and a `next_cursor`. Pass it as `cursor` to get the next page. When `next_cursor` is absent, you have everything.

## Errors

Errors always use one shape:

```json
{"error": {"code": "not_found", "message": "task not found"}}
```

A `422` lists every invalid field at once:

```json
{"error": {"code": "validation_failed", "message": "one or more fields are invalid",
           "details": {"schedule.cron": "invalid cron expression: ...", "runner.config.url": "must be an absolute http or https URL"}}}
```

Codes you will meet include `invalid_parameter` (400), `unauthorized` (401), `forbidden` and `application_disabled` (403), `not_found` (404), `conflict` and `limit_reached` (409), and `validation_failed` (422).

## Secrets in responses

Secret-looking headers, query parameters and environment variables are returned as `********`. Send `********` back unchanged to keep the stored value: see [Secrets](../guide/tasks#secrets).
