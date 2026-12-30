import { useState } from "react";
import { api, type Meta } from "../api";
import { useAsync } from "../hooks";
import { providerNames } from "./SignIn";
import { signOut, useSession } from "../session";
import { Button, Card, ErrorState, PageHeader, Spinner } from "../ui";

export function Settings() {
  const meta = useAsync<Meta>(() => api.meta(), []);
  const { user } = useSession();
  const [error, setError] = useState("");
  return (
    <>
      <PageHeader title="Settings" subtitle="Server information and your session." />
      <Card title="Server">
        {meta.status === "loading" && <Spinner />}
        {meta.status === "error" && <ErrorState error={meta.error} onRetry={meta.reload} />}
        {meta.status === "ready" && (
          <dl className="grid grid-cols-[180px_1fr] gap-y-2 border-t border-line px-4 py-4 text-[13px]">
            <dt className="text-fg-2">Version</dt>
            <dd className="font-mono">{meta.data.version}</dd>
            <dt className="text-fg-2">Runners available</dt>
            <dd className="font-mono">{meta.data.runners.join(", ")}</dd>
            {!user && (
              <>
                <dt className="text-fg-2">History retention</dt>
                <dd>
                  {meta.data.retention_days == null
                    ? "Kept forever (CLOCKWORK_RETENTION is off)"
                    : `Finished runs and webhook deliveries older than ${meta.data.retention_days} days are deleted`}
                </dd>
                <dt className="text-fg-2">Shell runner</dt>
                <dd>{meta.data.shell_enabled ? "Enabled (CLOCKWORK_ENABLE_SHELL=true)" : "Disabled"}</dd>
              </>
            )}
          </dl>
        )}
      </Card>
      <Card title="Session">
        <div className="flex items-center gap-4 border-t border-line px-4 py-4 text-[13px] text-fg-2">
          <span className="min-w-0 flex-1 break-words">
            {user
              ? `You are signed in as ${user.email || user.name} with ${providerNames[user.provider]}.`
              : "You are signed in with the admin token, stored in this browser only."}
          </span>
          {error && (
            <span role="alert" className="text-danger">
              {error}
            </span>
          )}
          <Button onClick={() => signOut().catch((e: Error) => setError(e.message))}>Sign out</Button>
        </div>
      </Card>
    </>
  );
}
