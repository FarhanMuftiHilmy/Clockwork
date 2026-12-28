import { useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api, DEFAULT_APP_ID, type Invitation, type Member, type NewInvitation, type Role } from "../api";
import { formatDateTime, relativeTime } from "../format";
import { useAsync } from "../hooks";
import { useSession } from "../session";
import { Badge, Button, Card, ConfirmDialog, EmptyState, ErrorState, PageHeader, Spinner, inputClass } from "../ui";
import { providerNames } from "./SignIn";
import { OneTimeSecret } from "./Webhooks";

const roles: Role[] = ["viewer", "editor", "owner"];

/** What each role may do, in the words of the role picker. */
const roleHelp: Record<Role, string> = {
  viewer: "Viewers can look at tasks, runs, monitors and webhooks.",
  editor: "Editors can also create, change, run and delete them.",
  owner: "Owners can also manage API keys and members.",
};

/** Who can use an application. A user sees the one they work in; the operator picks one. */
export function Members() {
  const { user, appId } = useSession();
  if (user) return <AppMembers key={appId} appId={appId} />;
  return <OperatorMembers />;
}

function OperatorMembers() {
  const [params, setParams] = useSearchParams();
  // The default application cannot have members.
  const apps = useAsync(() => api.applications().then((list) => list.filter((a) => a.id !== DEFAULT_APP_ID)), []);

  if (apps.status === "loading") return <Spinner />;
  if (apps.status === "error") return <ErrorState error={apps.error} onRetry={apps.reload} />;
  const chosen = apps.data.find((a) => a.id === params.get("application_id")) ?? apps.data[0];
  if (!chosen) {
    return (
      <>
        <PageHeader title="Members" />
        <Card>
          <EmptyState title="No applications to share" body="Approve a user to give them a personal application, or create an application on the Integrations page." />
        </Card>
      </>
    );
  }
  return (
    <AppMembers
      key={chosen.id}
      appId={chosen.id}
      picker={
        <select
          aria-label="Application"
          className={`${inputClass} max-w-[260px] bg-surface`}
          value={chosen.id}
          onChange={(e) => setParams({ application_id: e.target.value })}
        >
          {apps.data.map((a) => (
            <option key={a.id} value={a.id}>
              {a.name}
            </option>
          ))}
        </select>
      }
    />
  );
}

function AppMembers({ appId, picker }: { appId: string; picker?: React.ReactNode }) {
  const { user, canManage, reload } = useSession();
  const manage = canManage(appId);
  const members = useAsync(() => api.listMembers(appId), [appId]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [toRemove, setToRemove] = useState<Member | null>(null);
  const [removed, setRemoved] = useState("");

  async function act(member: Member, fn: () => Promise<unknown>, done?: () => void) {
    setBusy(true);
    setError("");
    try {
      await fn();
      done?.();
      // A change to one's own role changes what the whole UI offers.
      if (member.user_id === user?.id) reload();
      else members.reload();
    } catch (ex) {
      setError((ex as Error).message);
      members.reload();
    } finally {
      setBusy(false);
      setToRemove(null);
    }
  }

  const label = (m: Member) => m.name || m.email;
  const leaving = !!toRemove && toRemove.user_id === user?.id;

  return (
    <>
      <PageHeader title="Members" subtitle="People who can use this application, and what they may do." actions={picker} />
      {error && (
        <p role="alert" className="rounded-md border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
          {error}
        </p>
      )}
      {removed && (
        <div role="status" className="flex flex-wrap items-center gap-3 rounded-md border border-warn/40 bg-warn/10 px-3 py-2.5 text-[13px]">
          <p className="min-w-0 flex-1">
            {removed} no longer has access. Anything they copied still works, so review the API keys and webhook endpoints under{" "}
            <Link to="/integrations" className="underline">
              Integrations
            </Link>{" "}
            and the check-in URLs under{" "}
            <Link to="/monitors" className="underline">
              Monitors
            </Link>
            .
          </p>
          <Button variant="ghost" onClick={() => setRemoved("")}>
            Dismiss
          </Button>
        </div>
      )}
      <Card>
        {members.status === "loading" && <Spinner />}
        {members.status === "error" && <ErrorState error={members.error} onRetry={members.reload} />}
        {members.status === "ready" && members.data.length === 0 && <EmptyState title="No members" body="Invite someone with a link below." />}
        {members.status === "ready" && members.data.length > 0 && (
          <ul>
            {members.data.map((m) => (
              <li key={m.user_id} className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-4 py-3 text-[13px] first:border-t-0">
                <div className="min-w-[180px] flex-1">
                  <span className="break-words font-medium">{label(m)}</span>
                  {m.user_id === user?.id && <span className="text-fg-3"> (you)</span>}
                  <span className="block break-words text-xs text-fg-3">
                    {m.email} · {providerNames[m.provider]}
                  </span>
                </div>
                {manage ? (
                  <select
                    aria-label={`Role of ${label(m)}`}
                    className={`${inputClass} max-w-[120px]`}
                    value={m.role}
                    disabled={busy}
                    onChange={(e) => act(m, () => api.setMemberRole(appId, m.user_id, e.target.value as Role))}
                  >
                    {roles.map((r) => (
                      <option key={r}>{r}</option>
                    ))}
                  </select>
                ) : (
                  <Badge tone="neutral">{m.role}</Badge>
                )}
                {(manage || m.user_id === user?.id) && (
                  <Button variant="ghost" className="hover:text-danger" disabled={busy} onClick={() => setToRemove(m)}>
                    {m.user_id === user?.id ? "Leave" : "Remove"}
                  </Button>
                )}
              </li>
            ))}
          </ul>
        )}
      </Card>
      {manage && <Invitations appId={appId} />}
      <ConfirmDialog
        open={!!toRemove}
        title={leaving ? "Leave this application?" : `Remove ${toRemove ? label(toRemove) : ""}?`}
        body={
          leaving
            ? "You lose access immediately. An owner has to invite you to come back."
            : "They lose access immediately. The tasks they created stay and keep running."
        }
        confirmLabel={leaving ? "Leave" : "Remove member"}
        busy={busy}
        onConfirm={() =>
          toRemove && act(toRemove, () => api.removeMember(appId, toRemove.user_id), () => !leaving && setRemoved(label(toRemove)))
        }
        onCancel={() => setToRemove(null)}
      />
    </>
  );
}

/** Invitation links: to an application with a role, or without appId to Clockwork itself. */
export function Invitations({ appId }: { appId?: string }) {
  const list = useAsync(() => api.listInvitations(appId), [appId]);
  const [role, setRole] = useState<Role>("viewer");
  const [created, setCreated] = useState<NewInvitation | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function act(fn: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (ex) {
      setError((ex as Error).message);
    } finally {
      setBusy(false);
      list.reload();
    }
  }

  const revoke = (i: Invitation) =>
    act(async () => {
      await api.revokeInvitation(i.id, appId);
      if (created?.id === i.id) setCreated(null);
    });

  return (
    <Card title="Invitations">
      <div className="flex flex-col gap-3 border-t border-line px-4 py-4 text-[13px]">
        <p className="text-fg-2">
          {appId
            ? "Create a link and send it yourself. It lets one person join this application, works once and lasts 7 days."
            : "Create a link and send it yourself. It lets one person in without approval and gives them a personal application. It works once and lasts 7 days."}
        </p>
        <div className="flex flex-wrap items-center gap-2">
          {appId && (
            <select aria-label="Role for the invitation" className={`${inputClass} max-w-[120px]`} value={role} onChange={(e) => setRole(e.target.value as Role)}>
              {roles.map((r) => (
                <option key={r}>{r}</option>
              ))}
            </select>
          )}
          <Button disabled={busy} onClick={() => act(async () => setCreated(await (appId ? api.inviteToApplication(appId, role) : api.inviteUser())))}>
            Create invitation link
          </Button>
          {appId && <span className="text-xs text-fg-3">{roleHelp[role]}</span>}
        </div>
        {created && (
          <OneTimeSecret
            label={created.role ? `Invitation as ${created.role} created.` : "Invitation created."}
            value={created.url ?? created.token}
            onDismiss={() => setCreated(null)}
          />
        )}
        {error && (
          <p role="alert" className="text-sm text-danger">
            {error}
          </p>
        )}
        {list.status === "loading" && <Spinner label="Loading invitations…" />}
        {list.status === "error" && <ErrorState error={list.error} onRetry={list.reload} />}
        {list.status === "ready" && list.data.length > 0 && (
          <ul className="rounded-md border border-line">
            {list.data.map((i) => (
              <li key={i.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-3 py-2 first:border-t-0">
                <span className="font-medium">{i.role ?? "personal application"}</span>
                <span className="text-xs text-fg-3">created {formatDateTime(i.created_at)}</span>
                <span className="text-xs text-fg-3" title={i.expires_at}>
                  expires {relativeTime(i.expires_at)}
                </span>
                <span className="flex-1" />
                <Button variant="ghost" className="hover:text-danger" disabled={busy} onClick={() => revoke(i)}>
                  Revoke
                </Button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Card>
  );
}
