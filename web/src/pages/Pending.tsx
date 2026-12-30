import { useEffect, useState } from "react";
import { api, ApiError, type User } from "../api";
import { signOut } from "../session";
import { Button } from "../ui";
import { GateCard, providerNames } from "./SignIn";

/** How often the waiting page asks whether the account was approved. */
export const PENDING_POLL_MS = 15_000;

/** Shown until the operator approves the account; continues by itself once they do. */
export function Pending({ user, onChange }: { user: User; onChange: () => void }) {
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    const check = () =>
      api.meta().then(
        (m) => {
          if (!cancelled && (m.principal.type !== "user" || m.principal.user.status !== "pending")) onChange();
        },
        (e: Error) => {
          // A rejected account loses its session. A server that is briefly away is not a reason to stop waiting.
          if (!cancelled && e instanceof ApiError && e.status === 401) onChange();
        },
      );
    const timer = setInterval(check, PENDING_POLL_MS);
    window.addEventListener("focus", check);
    return () => {
      cancelled = true;
      clearInterval(timer);
      window.removeEventListener("focus", check);
    };
  }, [onChange]);

  return (
    <GateCard title="Waiting for approval">
      <p className="text-sm text-fg-2">
        Your request has been sent to the operator of this Clockwork. This page continues by itself once they approve it, and you can also come back later.
      </p>
      <p className="mt-4 break-words text-[13px]">
        {user.name || user.email}
        <span className="block text-xs text-fg-3">
          {user.email} · {providerNames[user.provider]}
        </span>
      </p>
      {error && (
        <p role="alert" className="mt-3 text-sm text-danger">
          {error}
        </p>
      )}
      <Button className="mt-5" onClick={() => signOut().catch((e: Error) => setError(e.message))}>
        Sign out
      </Button>
    </GateCard>
  );
}
