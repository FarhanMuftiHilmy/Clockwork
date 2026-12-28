import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { useSearchParams } from "react-router-dom";
import { api, ApiError, setToken, type ProviderName } from "../api";
import { useAsync } from "../hooks";
import { Button, Field, Spinner, inputClass } from "../ui";

/** Leaves the UI for a provider's sign-in page. An object, so tests can replace it. */
export const browser = { go: (url: string) => window.location.assign(url) };

const messages: Record<string, string> = {
  denied: "The sign-in was cancelled.",
  expired: "That sign-in took too long or was started in another browser. Try again.",
  failed: "The sign-in did not work. Try again in a moment.",
  refused: "This account may not sign in. Ask the person who runs this Clockwork.",
  invite_only: "New accounts need an invitation. Ask the person who runs this Clockwork for a link.",
  invitation_invalid: "That invitation has been used, revoked or has expired. Ask for a new one.",
  too_many_pending: "Too many people are waiting for approval right now. Try again later.",
};

/** The text for a ?signin_error= code from the server. */
export const signInMessage = (code: string): string => (Object.hasOwn(messages, code) ? messages[code]! : "The sign-in did not work. Try again.");

/** The centred card used before someone is let in. */
export function GateCard({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex h-full items-center justify-center p-4">
      <div className="w-[400px] max-w-full rounded-xl border border-line bg-surface p-6">
        <div className="mb-5 flex items-center gap-2.5">
          <svg width="24" height="24" viewBox="0 0 24 24" fill="none" aria-hidden>
            <circle cx="12" cy="12" r="9" stroke="var(--color-brass)" strokeWidth="2" />
            <path d="M12 7v5l3 2" stroke="var(--color-brass)" strokeWidth="2" strokeLinecap="round" />
          </svg>
          <h1 className="text-lg font-semibold">{title}</h1>
        </div>
        {children}
      </div>
    </div>
  );
}

export const providerNames: Record<ProviderName, string> = { google: "Google", github: "GitHub" };

const providerIcons: Record<ProviderName, ReactNode> = {
  google: (
    <svg width="16" height="16" viewBox="0 0 24 24" aria-hidden>
      <path fill="#4285F4" d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92a5.06 5.06 0 0 1-2.2 3.32v2.77h3.57c2.08-1.92 3.27-4.74 3.27-8.1Z" />
      <path fill="#34A853" d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84A11 11 0 0 0 12 23Z" />
      <path fill="#FBBC05" d="M5.84 14.1a6.6 6.6 0 0 1 0-4.2V7.06H2.18a11 11 0 0 0 0 9.88l3.66-2.84Z" />
      <path fill="#EA4335" d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1A11 11 0 0 0 2.18 7.06L5.84 9.9C6.71 7.31 9.14 5.38 12 5.38Z" />
    </svg>
  ),
  github: (
    <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden>
      <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82a7.6 7.6 0 0 1 4 0c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z" />
    </svg>
  ),
};

/** Sign-in with a provider, or as the operator. An invitation travels along with the sign-in. */
export function SignIn({ invitation }: { invitation?: string }) {
  const providers = useAsync(() => api.authProviders(), []);
  const [params, setParams] = useSearchParams();
  // Kept in state and removed from the address, so it does not come back after signing in and out.
  const [error, setError] = useState(() => (params.has("signin_error") ? signInMessage(params.get("signin_error")!) : ""));
  const [busy, setBusy] = useState<ProviderName | null>(null);
  const [asOperator, setAsOperator] = useState(false);

  useEffect(() => {
    if (params.has("signin_error")) setParams({}, { replace: true });
  }, [params, setParams]);

  // Coming back with the Back button can restore this page as it was left.
  useEffect(() => {
    const restore = () => setBusy(null);
    window.addEventListener("pageshow", restore);
    return () => window.removeEventListener("pageshow", restore);
  }, []);

  async function start(p: ProviderName) {
    setBusy(p);
    setError("");
    try {
      browser.go(await api.startSignIn(p, invitation));
    } catch (ex) {
      setError((ex as Error).message);
      setBusy(null);
    }
  }

  if (providers.status === "loading") {
    return (
      <GateCard title="Sign in to Clockwork">
        <Spinner />
      </GateCard>
    );
  }
  // Without a provider, or if asking failed, the admin token is the way in.
  const { providers: names, signup } = providers.status === "ready" ? providers.data : { providers: [], signup: "approval" };
  const tokenOnly = names.length === 0;

  return (
    <GateCard title={invitation && !asOperator ? "You're invited to Clockwork" : "Sign in to Clockwork"}>
      {error && (
        <p role="alert" className="mb-4 rounded-md border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
          {error}
        </p>
      )}
      {tokenOnly || asOperator ? (
        <OperatorForm />
      ) : (
        <div className="flex flex-col gap-2.5">
          {names.map((p) => (
            <Button key={p} className="w-full justify-center" disabled={busy !== null} onClick={() => start(p)}>
              {providerIcons[p]}
              {busy === p ? `Opening ${providerNames[p]}…` : `Continue with ${providerNames[p]}`}
            </Button>
          ))}
          <p className="mt-1 text-xs text-fg-3">
            {invitation
              ? "Sign in to accept the invitation."
              : signup === "approval"
                ? "New here? Sign in to ask for access. The operator approves new accounts."
                : signup === "invite"
                  ? "New accounts need an invitation link."
                  : "New here? Signing in creates your account."}
          </p>
        </div>
      )}
      {!tokenOnly && (
        <button type="button" className="mt-5 text-xs text-fg-3 underline hover:text-fg-2" onClick={() => setAsOperator((v) => !v)}>
          {asOperator ? "Back to sign-in" : "Sign in as operator"}
        </button>
      )}
    </GateCard>
  );
}

/** Asks for the admin token and verifies it against the API before storing it. */
function OperatorForm() {
  const [value, setValue] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    const candidate = value.trim();
    try {
      const meta = await api.verifyToken(candidate);
      if (meta.principal?.type === "application") {
        setError("That is an application API key. The web UI needs the admin token.");
        return;
      }
      setToken(candidate); // only store a token the server accepted
    } catch (err) {
      setError(err instanceof ApiError && err.status === 401 ? "That token was rejected." : (err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={submit}>
      <Field label="Admin token" hint="The value of CLOCKWORK_ADMIN_TOKEN on the server." error={error}>
        <input
          type="password"
          autoFocus
          autoComplete="current-password"
          className={inputClass}
          value={value}
          onChange={(e) => setValue(e.target.value)}
          aria-invalid={!!error}
        />
      </Field>
      <Button variant="primary" type="submit" className="mt-5 w-full justify-center" disabled={busy || !value.trim()}>
        {busy ? "Checking…" : "Continue"}
      </Button>
    </form>
  );
}
