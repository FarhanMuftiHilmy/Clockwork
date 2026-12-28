import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api, type Meta } from "../api";
import { signOut, storeApp } from "../session";
import { Button } from "../ui";
import { GateCard } from "./SignIn";

/** The token of an invitation link, <UI address>/invite#cwi_…, or "". */
export const invitationToken = (hash: string): string => /^#(cwi_[\w-]+)$/.exec(hash)?.[1] ?? "";

/** An invitation link opened by someone who is already signed in. */
export function Invite({ token, principal, onAccepted }: { token: string; principal: Meta["principal"]; onAccepted: () => void }) {
  const navigate = useNavigate();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function run(fn: () => Promise<void>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (ex) {
      setError((ex as Error).message);
      setBusy(false);
    }
  }

  const accept = () =>
    run(async () => {
      await api.acceptInvitation(token);
      // Open the application they just joined, if we can tell which one it is.
      const before = principal.type === "user" ? principal.memberships.map((m) => m.application_id) : [];
      const now = await api.meta().catch(() => null);
      const joined = now?.principal.type === "user" ? now.principal.memberships.find((m) => !before.includes(m.application_id)) : undefined;
      if (joined) storeApp(joined.application_id);
      navigate("/", { replace: true });
      onAccepted();
    });

  return (
    <GateCard title="You're invited to Clockwork">
      {!token ? (
        <p className="text-sm text-fg-2">This invitation link is incomplete. Copy the whole link and open it again.</p>
      ) : principal.type !== "user" ? (
        <p className="text-sm text-fg-2">
          You are signed in as the operator, who cannot accept invitations. Sign out to accept it with your own account. To give it to someone else, send
          them the link unused.
        </p>
      ) : (
        <p className="text-sm text-fg-2">
          Accept it as <span className="break-words font-medium text-fg">{principal.user.email || principal.user.name}</span>? An invitation works once.
        </p>
      )}
      {error && (
        <p role="alert" className="mt-3 text-sm text-danger">
          {error}
        </p>
      )}
      <div className="mt-5 flex flex-wrap items-center gap-2">
        {token && principal.type === "user" && (
          <Button variant="primary" disabled={busy} onClick={accept}>
            {busy ? "Working…" : "Accept invitation"}
          </Button>
        )}
        {token && (
          <Button disabled={busy} onClick={() => run(signOut)}>
            {principal.type === "user" ? "Use another account" : "Sign out"}
          </Button>
        )}
        <Link to="/" className="px-2 text-[13px] text-fg-2 hover:text-fg">
          Not now
        </Link>
      </div>
    </GateCard>
  );
}
