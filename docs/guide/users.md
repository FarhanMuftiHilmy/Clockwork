# Users and sign-in

By default only the operator uses the web UI, with the admin token. Configure Google or GitHub and other people can sign in too. Each person sees only the [applications](./applications) they are a member of.

You need two things: an address where people open Clockwork, and an OAuth client at one or both providers.

## Set it up

### 1. Choose the address

Set `CLOCKWORK_UI_URL` to the address people type to open the web UI, without a path:

```sh
CLOCKWORK_UI_URL=https://clockwork.example.com
```

It must be `https`, with one exception for trying it out: `http://localhost:8080`. Only people's browsers have to reach it, so it can stay on a private network or VPN. The server itself must be able to reach Google or GitHub.

### 2. Create an OAuth client

You can use either provider, or both.

**Google**

1. In the [Google Cloud console](https://console.cloud.google.com/), pick or create a project and set up its OAuth consent screen. The basic scopes (`openid`, `email`, `profile`) are all Clockwork asks for.
2. Create an OAuth client ID of type **Web application**.
3. Add this authorized redirect URI: `<CLOCKWORK_UI_URL>/api/v1/auth/google/callback`.
4. Copy the client ID and the client secret.

While the consent screen is in *Testing*, only the test users you list there can sign in. Google also refuses redirect URIs on private host names, such as `clockwork.lan`; `localhost` is allowed.

**GitHub**

1. Open **Settings → Developer settings → OAuth Apps** in your account or organization, and choose **New OAuth App**.
2. Set the homepage URL to `<CLOCKWORK_UI_URL>`, and the authorization callback URL to `<CLOCKWORK_UI_URL>/api/v1/auth/github/callback`.
3. Copy the client ID and generate a client secret.

### 3. Configure Clockwork

Add what you copied to `.env`, and keep that file out of version control:

```sh
CLOCKWORK_GOOGLE_CLIENT_ID=…
CLOCKWORK_GOOGLE_CLIENT_SECRET=…
CLOCKWORK_GITHUB_CLIENT_ID=…
CLOCKWORK_GITHUB_CLIENT_SECRET=…
```

Then restart it with `docker compose up -d`. The sign-in page now shows a button for each provider. An ID without its secret, or a missing `CLOCKWORK_UI_URL`, stops the server at startup with a message saying so.

As the operator, you still sign in with the admin token, behind **Sign in as operator**. It keeps working when a provider is down.

## Let people in

`CLOCKWORK_AUTH_SIGNUP` decides what happens when someone new signs in:

| Value | A new person |
|---|---|
| `approval` (default) | Waits until you approve them. |
| `invite` | Is refused, unless they have an invitation link. |
| `open` | Gets in at once. Don't use this on a public address: anyone with a Google or GitHub account could run tasks on your server. |

**Approving.** Requests appear under **Users**, with a count in the menu. Check the email address, then choose **Approve** or **Reject**. If the address is missing, the provider has not verified it. The person's page continues by itself after you approve them. Clockwork sends no email, so nobody is notified otherwise. A rejected person can't ask again unless you delete their account. Requests expire after 30 days, and at most 100 can wait at once.

**Inviting.** Under **Users**, **Create invitation link** makes a link that lets one person in without approval. Send it yourself, privately: whoever opens it first can use it. It works once and lasts 7 days.

Someone you approve or invite this way, or who gets in with `open`, has a **personal application**, which they own. It is an ordinary application: other people can join it.

## Share an application

Owners add people to an application on its **Members** page, by creating an invitation link for a role. The operator can do this for every application except the default one. Accepting an owner's or operator's invitation also lets in someone who has no account yet, or is waiting for approval. They then see just that application, without a personal one. It does not let in someone the operator rejected or disabled.

| | Viewer | Editor | Owner |
|---|---|---|---|
| See tasks, runs, monitors and webhooks | yes | yes | yes |
| Create, change, run and delete them | | yes | yes |
| Manage API keys | | | yes |
| Invite, change and remove members | | | yes |

Someone in several applications switches between them at the top of the menu.

Users have the same restrictions as [API keys](./applications#what-an-application-can-and-cannot-do): no shell tasks, public addresses only, and the application limits. No user can become an operator, and nobody can be a member of the default application.

## Remove someone

- **From one application:** an owner removes them on the **Members** page. Members can also leave by themselves. The last owner can't leave or be removed until someone else is an owner.
- **From Clockwork:** the operator disables or deletes them under **Users**. Disabling can be undone. Deleting also removes their memberships, and the invitation links they made stop working. If they were an application's only owner, it stays without one: invite a new owner on its **Members** page.

Both take effect at once. The tasks they created belong to the application, so they stay and keep running.

::: warning Review what they may have copied
API keys, webhook endpoints and check-in URLs belong to the application, not to a person, and keep working. After removing someone, revoke the keys they knew under **Integrations**, check the webhook endpoints there, and replace check-in URLs under **Monitors**.
:::

## Good to know

- **Google and GitHub accounts are separate**, even with the same email address. Someone who signs in with both has two accounts.
- **Sessions** last 30 days, or end after 7 days without use. Signing out ends the session in that browser.
- **Request logs** contain `user_id` for each call a user makes, never their email address.
- `clockwork_logins_total` counts sign-ins and failures; see [Monitoring](./monitoring#server).

If something doesn't work, see [Troubleshooting](./troubleshooting#signing-in). How it is protected is under [Security](./security#users-and-sessions), and the reasons behind the design are in the [design note](../reference/users-design).
