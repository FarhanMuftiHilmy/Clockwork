import { useState } from "react";
import { api, type User, type UserStatus } from "../api";
import { formatDateTime, relativeTime } from "../format";
import { useAsync } from "../hooks";
import { Badge, Button, Card, ConfirmDialog, EmptyState, ErrorState, PageHeader, Spinner } from "../ui";
import { Invitations } from "./Members";
import { providerNames } from "./SignIn";

const statusTone: Record<UserStatus, "ok" | "info" | "warn" | "neutral"> = { pending: "info", active: "ok", rejected: "neutral", disabled: "warn" };

/** Tells the navigation that the number of waiting accounts may have changed. */
export const USERS_CHANGED = "clockwork:users";

/** The operator's view of everyone who signed in or asked for access. */
export function Users() {
  const users = useAsync(() => api.listUsers(), []);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [toDelete, setToDelete] = useState<User | null>(null);

  async function act(fn: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (ex) {
      setError((ex as Error).message);
    } finally {
      setBusy(false);
      setToDelete(null);
      users.reload();
      window.dispatchEvent(new Event(USERS_CHANGED));
    }
  }

  const waiting = users.status === "ready" ? users.data.filter((u) => u.status === "pending") : [];
  const others = users.status === "ready" ? users.data.filter((u) => u.status !== "pending") : [];

  return (
    <>
      <PageHeader title="Users" subtitle="People who sign in with Google or GitHub. Each sees only the applications they are a member of." />
      {error && (
        <p role="alert" className="rounded-md border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
          {error}
        </p>
      )}
      {users.status === "loading" && <Spinner />}
      {users.status === "error" && <ErrorState error={users.error} onRetry={users.reload} />}
      {waiting.length > 0 && (
        <Card title={`Waiting for approval (${waiting.length})`}>
          <ul>
            {waiting.map((u) => (
              <Row key={u.id} user={u}>
                <Button variant="primary" disabled={busy} onClick={() => act(() => api.approveUser(u.id))}>
                  Approve
                </Button>
                <Button variant="ghost" className="hover:text-danger" disabled={busy} onClick={() => act(() => api.rejectUser(u.id))}>
                  Reject
                </Button>
              </Row>
            ))}
          </ul>
          <p className="border-t border-line px-4 py-2.5 text-xs text-fg-3">
            Check the email address before approving. Approving creates a personal application for the person; rejecting keeps the account, so they cannot ask again.
          </p>
        </Card>
      )}
      {users.status === "ready" && (
        <Card title="Everyone">
          {others.length === 0 ? (
            <EmptyState title="No users yet" body="People appear here after they sign in for the first time." />
          ) : (
            <ul>
              {others.map((u) => (
                <Row key={u.id} user={u}>
                  {u.status === "rejected" && (
                    <Button variant="ghost" disabled={busy} onClick={() => act(() => api.approveUser(u.id))}>
                      Approve
                    </Button>
                  )}
                  {(u.status === "active" || u.status === "disabled") && (
                    <Button variant="ghost" disabled={busy} onClick={() => act(() => api.setUserEnabled(u.id, u.status === "disabled"))}>
                      {u.status === "active" ? "Disable" : "Enable"}
                    </Button>
                  )}
                  <Button variant="ghost" className="hover:text-danger" disabled={busy} onClick={() => setToDelete(u)}>
                    Delete
                  </Button>
                </Row>
              ))}
            </ul>
          )}
        </Card>
      )}
      <Invitations />
      <ConfirmDialog
        open={!!toDelete}
        title={`Delete ${toDelete?.name || toDelete?.email}?`}
        body={
          toDelete?.status === "rejected"
            ? "The account is removed. If they sign in again, it counts as a new request."
            : "The account, its sessions and its memberships are removed. Their applications stay and their tasks keep running, and invitations they created stop working. To only stop them signing in, disable the account instead."
        }
        confirmLabel="Delete user"
        busy={busy}
        onConfirm={() => toDelete && act(() => api.deleteUser(toDelete.id))}
        onCancel={() => setToDelete(null)}
      />
    </>
  );
}

function Row({ user: u, children }: { user: User; children: React.ReactNode }) {
  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line px-4 py-3 text-[13px]">
      <div className="min-w-[200px] flex-1">
        <span className="break-words font-medium">{u.name || u.email}</span>
        <span className="block break-words text-xs text-fg-3">
          {u.email} · {providerNames[u.provider]}
        </span>
      </div>
      <Badge tone={statusTone[u.status]}>{u.status}</Badge>
      <span className="text-xs text-fg-3" title={formatDateTime(u.last_login_at ?? u.created_at)}>
        {u.status === "pending" ? `asked ${relativeTime(u.created_at)}` : u.last_login_at ? `signed in ${relativeTime(u.last_login_at)}` : "never signed in"}
      </span>
      <div className="flex gap-1">{children}</div>
    </li>
  );
}
