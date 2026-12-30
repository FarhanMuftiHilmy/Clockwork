# Design note: users (M14)

Status: **accepted and built** in M14, except the live test with real accounts, which is still to be done. Linear: CLK-23. What was agreed is under [Decisions](#decisions). The user guide is [Users and sign-in](../guide/users).

## Problem

The web UI has one credential, the admin token, and it sees everything. Two people can't share a Clockwork without sharing that token, one person's access can't be removed without changing it for everyone, and nobody can be given access to only their own tasks.

Applications already solve the isolation half: each has its own tasks, runs, webhooks and monitors, and cannot see another's. What is missing is people.

## Goals

- People sign in to the web UI with Google or GitHub.
- A person sees only the applications they are a member of.
- Existing installs keep working unchanged until the operator configures a provider.
- Clockwork stores no passwords and sends no email.

## Concepts

- **Operator**: whoever holds the admin token. Unchanged: sees everything, and is the way in if a provider is down or misconfigured.
- **User**: a person who has signed in with Google or GitHub.
- **Membership**: a user's role in one application. Applications stay the isolation boundary, and tasks, monitors and webhooks still belong to an application, never to a user.
- **Personal application**: an ordinary application created for a user the operator approves or invites, with that user as its owner. This is what makes Clockwork "per user".

A task therefore keeps running when the person who created it leaves, and sharing work means adding a member, not moving data.

### Roles

| | Viewer | Editor | Owner |
|---|---|---|---|
| Read tasks, runs, monitors, webhooks and stats | yes | yes | yes |
| Create, change, run and delete them | | yes | yes |
| List, create and revoke API keys | | | yes |
| Invite, change and remove members | | | yes |

- API keys are for owners only, because a key keeps working after the person who copied it is removed.
- An application with members always keeps at least one owner. Removing or demoting the last one answers `409 last_owner`. Membership changes lock the application row, so two owners cannot demote each other at once.
- Creating, renaming, disabling and deleting applications stays with the operator.

### The default application has no members

`app_clockwork` may run shell tasks, may reach private addresses, and is exempt from the per-application limits. Membership in it would hand all of that to a user, so it is refused in the service and by a database constraint. Users get the same restrictions as API keys: no shell, public addresses only, and the `CLOCKWORK_APP_*` limits.

## Signing in

### Providers

| | Google | GitHub |
|---|---|---|
| Protocol | OpenID Connect | OAuth 2.0. GitHub has no OpenID Connect sign-in for users, so the profile comes from its API. |
| Scopes | `openid email profile` | `user:email` |
| Stable identifier | `sub` claim of the ID token | numeric `id` from `GET /user` |
| Email used | `email`, if `email_verified` | the primary address, if verified, from `GET /user/emails` |

Both use the authorization code flow with PKCE. For Google, the ID token's signature, issuer, audience, expiry and nonce are checked. Provider tokens are used once to read the profile and then discarded.

**An identity is (provider, stable identifier), never the email address.** Addresses change hands, and GitHub logins can be renamed and reused. Signing in with Google and later with GitHub makes two separate users even if the address matches; joining accounts automatically by email is a known way to take one over.

### Flow

1. The UI calls `POST /api/v1/auth/{provider}/start`. The server answers with the provider's URL and sets a 10-minute `HttpOnly` cookie holding the state, the nonce, the PKCE verifier and any invitation token.
2. The UI navigates to that URL. A plain form post would not work: the UI's `form-action 'self'` policy also applies to redirects in some browsers.
3. The provider returns to `GET /api/v1/auth/{provider}/callback`. The server checks the state against the cookie, exchanges the code and finds the user by identity.
4. It creates a session and redirects to a fixed path in the UI. No return address is taken from the request, so there is no open redirect.

The flow keeps nothing in memory, so any instance can handle the callback.

### Who may sign in

Being able to sign in with Google proves who someone is, not that they are welcome. `CLOCKWORK_AUTH_SIGNUP` decides what happens to a new person without an invitation:

| Mode | A new person without an invitation |
|---|---|
| `approval` (default) | gets a pending account, and waits for the operator |
| `invite` | is refused, and no account is created |
| `open` | gets in at once, with a personal application |

The guide will advise against `open` on a public address: Clockwork has had no external security review, and there are no per-user quotas or abuse controls.

An invitation works in every mode and skips the wait, because someone has already chosen that person:

| Invitation from | Creates an account | Gives |
|---|---|---|
| The operator, to Clockwork | yes | a personal application, as owner |
| The operator or an owner, to an application | yes, if needed | the invited role in that application only |

An owner can therefore bring in a colleague without giving them space of their own on the server.

### Approval

A user is `pending`, `active`, `rejected` or `disabled`. Only an `active` user can do anything.

- A pending user can sign in, but `GET /meta`, signing out and accepting an invitation are all they can call; everything else answers `403 account_pending`. The UI shows a waiting page that checks `/meta` and continues once they are approved.
- **Approving** makes the user active and creates their personal application, in one transaction. Approving twice creates one application.
- **Rejecting** deletes their sessions and keeps the account as `rejected`, so signing in again does not make a new request. The operator can still approve them later.
- Accepting an invitation makes a pending user active. It does not reactivate a rejected or disabled one: an owner must not be able to overrule the operator.
- At most 100 accounts can be pending. Beyond that, a new person is told to try later. Requests are deleted after 30 days without a decision.
- Clockwork sends no email, so the operator sees a count of pending requests in the UI, and the person finds out by coming back. Synapse can send both messages later.

### Invitations

- A link, `<UI URL>/invite#cwi_…`, that the inviter copies and sends themselves. The token follows the `#`, so it reaches neither server logs nor `Referer` headers.
- 256 random bits, shown once, stored as a SHA-256 hash, valid for 7 days, single use. It can be revoked while pending.
- Accepting is one transaction: mark the invitation used only if it is still unused, create the user if needed, make a pending user active, add the membership. Two people opening the same link cannot both get in.
- Accepting never lowers a role the user already has.
- An owner's link works only while they are still an active owner. Otherwise someone about to be removed could keep a link and come back with it.
- A forwarded link works for whoever opens it first. The members list shows who joined, and an owner can remove them.

### Sessions

- An opaque 256-bit token in a cookie. The database holds its SHA-256 hash. It is not a JWT, because a session must be revocable at once.
- Cookie: `__Host-clockwork_session`, `HttpOnly`, `Secure`, `SameSite=Lax`. On `http://localhost`, for development, the prefix and `Secure` are dropped.
- Expires after 7 days unused, and after 30 days in any case. `last_seen_at` is written at most once a minute, like API keys.
- Every request loads the user and their memberships from the database, so removing a member or disabling a user takes effect on the next request, on every instance.
- Signing out deletes the session. Disabling a user deletes all of theirs.

**CSRF.** Until now the API accepted only bearer tokens, which a browser never sends by itself. A cookie changes that. Besides `SameSite=Lax`, requests other than `GET` and `HEAD` that rely on the cookie are refused if `Sec-Fetch-Site` or `Origin` shows another site (`http.CrossOriginProtection` in the standard library). Bearer requests are unaffected.

**One credential per request.** If an `Authorization` header is present, only it counts. A bad token answers 401 and never falls back to the cookie.

## Access checks

This is the risky part of the milestone. Today a principal is either the admin or one application, and the code relies on it:

- `Principal.AppID()` returns `""` for the admin, and an empty application filter means *every application*. A user principal that returned `""` by mistake would list everyone's data.
- `Principal.owns()` answers yes or no. It cannot tell a viewer from an editor.
- Creating a task without an `application_id` puts it in `app_clockwork`.

So `AppID()` and `owns()` are removed rather than extended, and the compiler then points at every caller:

```go
// can reports whether the caller may do this to resources of appID.
func (p Principal) can(a Action, appID string) bool // Read, Write, Manage

// scope resolves the application a list or create applies to. Only the admin
// can get allApps; everyone else gets one application or an error.
func (p Principal) scope(a Action, requested string) (Scope, error)
```

- The zero `Principal` can do nothing.
- API keys keep today's behaviour: `Read` and `Write` on their own application, and never `Manage`.
- A resource in an application the user is not a member of answers 404, as for API keys. A member whose role is too low gets `403 insufficient_role`, since they already know it exists.
- **Users must name the application** on lists, stats and creates. A missing `application_id` answers `422`. The UI has an application switcher and always sends it. The existing single-application queries and indexes then work as they are, and the domain packages (`tasks`, `executions`, `monitors`, `webhooks`) stay unaware of users.
- In a disabled application, members can read but not write (`403 application_disabled`).

The scheduler, executor, dispatcher and monitor sweep do not change.

## API

```
GET    /api/v1/auth/providers                       which sign-in buttons to show (public)
POST   /api/v1/auth/{provider}/start                (public)
GET    /api/v1/auth/{provider}/callback             (public)
POST   /api/v1/auth/logout

GET    /api/v1/applications                         a user gets their own, with their role
GET    /api/v1/applications/{id}                    members
       /api/v1/applications/{id}/keys…              now also owners

GET    /api/v1/applications/{id}/members            members
PATCH  /api/v1/applications/{id}/members/{userID}   change the role: owners
DELETE /api/v1/applications/{id}/members/{userID}   owners, or yourself to leave
GET    /api/v1/applications/{id}/invitations        owners
POST   /api/v1/applications/{id}/invitations        owners; the link is returned once
DELETE /api/v1/applications/{id}/invitations/{invID}
POST   /api/v1/invitations/accept                   for someone already signed in

GET    /api/v1/users?status=pending                 operator
POST   /api/v1/users/{id}/approve                   operator
POST   /api/v1/users/{id}/reject                    operator
PATCH  /api/v1/users/{id}                           operator: enable or disable
DELETE /api/v1/users/{id}                           operator
GET    /api/v1/invitations                          operator: invitations to Clockwork
POST   /api/v1/invitations                          operator
DELETE /api/v1/invitations/{invID}                  operator
```

`GET /meta` gains a `user` principal type with the user's name and memberships. API keys are still refused on everything under `/applications`.

The operator can also change members of any application, which covers an owner who has left.

## Data model

```sql
users (
  id            text primary key,          -- usr_…
  provider      text not null,             -- google|github
  subject       text not null,             -- the provider's stable identifier
  email         text not null default '',  -- for display only
  name          text not null default '',
  status        text not null,             -- pending|active|rejected|disabled
  created_at, updated_at, last_login_at,
  unique (provider, subject)
)

memberships (
  application_id text references applications on delete cascade,
  user_id        text references users on delete cascade,
  role           text not null,            -- owner|editor|viewer
  created_at,
  primary key (application_id, user_id),
  check (application_id <> 'app_clockwork')
)
-- index on user_id

sessions (
  token_hash    bytea primary key,
  user_id       text not null references users on delete cascade,
  created_at, last_seen_at, expires_at
)
-- indexes on user_id and expires_at

invitations (
  id             text primary key,         -- inv_…
  token_hash     bytea not null unique,
  application_id text references applications on delete cascade,  -- null: to Clockwork
  role           text,                     -- null when application_id is null
  invited_by     text references users on delete cascade,         -- null: the operator
  created_at, expires_at, used_at,
  used_by        text references users on delete set null,
  check (application_id <> 'app_clockwork')
)
```

The migration only adds tables. Expired sessions, invitations and pending accounts are deleted by an hourly sweep that runs even when `CLOCKWORK_RETENTION` is off.

**Personal data.** Clockwork stores a name, an email address and a provider identifier, and no avatar. Deleting a user removes them along with their sessions and memberships. Their applications stay, for the operator to reassign or delete.

## Configuration

| Variable | Default | |
|---|---|---|
| `CLOCKWORK_UI_URL` | empty | Where people open the web UI, such as `https://clockwork.example.com`. Required once a provider is set. Must be `https`, except on `localhost`. |
| `CLOCKWORK_GOOGLE_CLIENT_ID`, `CLOCKWORK_GOOGLE_CLIENT_SECRET` | empty | Turns on Google. |
| `CLOCKWORK_GITHUB_CLIENT_ID`, `CLOCKWORK_GITHUB_CLIENT_SECRET` | empty | Turns on GitHub. |
| `CLOCKWORK_AUTH_SIGNUP` | `approval` | `approval`, `invite` or `open`. |

An ID without its secret, or a provider without `CLOCKWORK_UI_URL`, stops the server at startup with a clear message.

`CLOCKWORK_UI_URL` is separate from `CLOCKWORK_PUBLIC_URL` on purpose. The [check-ins guide](../guide/check-ins) recommends exposing only `/api/v1/check-ins/` at the public URL, and a sign-in callback sent there would fail. The UI address only has to be reachable from the user's browser, so it can stay on a private network or VPN.

## Everywhere else

- **UI:** provider buttons on the sign-in page, with the admin token behind a "Sign in as operator" link; an application switcher; a *Members* page; a *Users* page for the operator, with approve and reject buttons and a count of pending requests; a waiting page for pending users; buttons hidden when the role does not allow them. Hiding is a convenience, and the server makes the decision.
- **MCP:** no change. `clockwork-mcp` keeps using an application API key, which an owner can now create without the operator.
- **Logs and metrics:** request logs gain the principal type and user ID, never the email. New counter: `clockwork_logins_total{provider,result}`.
- **Docs:** a *Users and sign-in* guide with setup steps for both providers, and updates to *Security*, *Applications*, *Configuration* and the security review brief.

## Security

| Risk | Mitigation |
|---|---|
| A user sees another's data | One `can`/`scope` check that denies by default. A test walks every route in the OpenAPI document with a non-member and each role, and fails for any route without a stated expectation. |
| Gaining operator powers | No user is an operator, and `app_clockwork` cannot have members. |
| Account takeover through a matching email | Identities are matched on the provider's identifier only. |
| Forged or replayed sign-in | State bound to the browser by a cookie, PKCE, a nonce, and full ID token checks for Google. |
| CSRF | `SameSite=Lax` plus the cross-origin check on cookie requests. |
| Stolen session | `HttpOnly` cookie, a strict CSP, only the hash stored, two expiry limits, immediate revocation. |
| Leaked invitation | Single use, 7 days, revocable, limited to one role in one application. |
| Someone keeps access after removal | Their session loses access at once. API keys, webhook endpoints and check-in URLs belong to the application and keep working, so the UI reminds the owner to review them. |
| Flood of account requests | Pending accounts can do nothing, are capped at 100 and expire after 30 days. `invite` mode creates none. |
| Provider outage | Existing sessions, API keys and the admin token keep working. Only new sign-ins fail. |

## Not in M14

- **Email.** Synapse can send invitations, approval messages and failure notices later. Failure notices can use today's webhooks. Invitations cannot simply become a `member.invited` webhook event: editors can add webhook endpoints, so an editor could receive an owner's invitation and use it. That needs a delivery channel only the operator controls. Synapse must also stay optional.
- **Email and password accounts**, which would need working email from the first day.
- **Users as operators.** The admin token stays the only way to operate Clockwork.
- **An audit log.** Request logs will show who made each call, but there is no history in the UI. A good next step.
- **Joining a Google and a GitHub identity into one user**, personal API tokens, users creating more applications, other identity providers, per-user quotas and billing.

## Build order

1. Replace `AppID()` and `owns()` with `can` and `scope`, with no change in behaviour. The existing tests must pass untouched.
2. Migration, users, memberships, sessions, and the route-by-role test.
3. Google and GitHub sign-in, approval, and invitations.
4. UI.
5. Guide, security brief, metrics, and a live test.

## Exit criteria

- The route-by-role test covers every route in the OpenAPI document for: no credentials, API key, pending user, non-member, viewer, editor, owner and operator.
- Sign-in tests against a fake provider: wrong state, wrong nonce, wrong audience, expired ID token, unverified email, and a new person without an invitation in each signup mode.
- Approval: a pending user can reach nothing but `/meta`, sign-out and accepting an invitation; approving twice at once creates one application; a rejected user cannot ask again or get in through an owner's invitation; the cap on pending accounts holds.
- Two users with the same email from different providers stay separate.
- Postgres tests: one invitation accepted twice at once admits one person; two owners demoting each other at once leave one owner; removing a member takes effect on the next request.
- A cross-origin `POST` with a valid session cookie is refused, and a bad bearer token with a valid cookie answers 401.
- With no provider configured, the existing acceptance check passes unchanged.
- A live test with real Google and GitHub accounts: two people ask and are approved, get two personal applications, neither sees the other's tasks, then one invites the other as a viewer.
- OpenAPI lists the new routes; docs build with no dead links; CI green.

## Decisions

1. Sign-in is with Google and GitHub. Email waits for Synapse, which stays optional.
2. New people need the operator's approval by default. `invite` and `open` are available.
3. Personal applications come with the operator's approval or invitation, or with `open` signup. Someone an owner invites sees just the shared application.
4. There are three roles: owner, editor and viewer.
5. No user can be an operator. The admin token remains the only one.
