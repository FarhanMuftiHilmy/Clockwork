import { NavLink, Outlet, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { useEffect, useState, type ReactNode } from "react";
import { api } from "./api";
import { useAsync } from "./hooks";
import { USERS_CHANGED } from "./pages/Users";
import { signOut, useSession } from "./session";
import { Button, EmptyState, inputClass } from "./ui";

const icon = (d: ReactNode) => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
    {d}
  </svg>
);

const NAV = [
  {
    to: "/",
    label: "Dashboard",
    icon: icon(
      <>
        <rect width="7" height="9" x="3" y="3" rx="1" />
        <rect width="7" height="5" x="14" y="3" rx="1" />
        <rect width="7" height="9" x="14" y="12" rx="1" />
        <rect width="7" height="5" x="3" y="16" rx="1" />
      </>,
    ),
  },
  { to: "/tasks", label: "Tasks", icon: icon(<><circle cx="12" cy="12" r="9" /><path d="M12 7v5l3 2" /></>) },
  { to: "/executions", label: "Executions", icon: icon(<path d="M22 12h-4l-3 9L9 3l-3 9H2" />) },
  {
    to: "/monitors",
    label: "Monitors",
    icon: icon(<><path d="M2 12h4l2-5 4 10 2-5h8" /><circle cx="19" cy="5" r="2" /></>),
  },
  {
    to: "/integrations",
    label: "Integrations",
    icon: icon(<><path d="M12 22v-5" /><path d="M9 8V2" /><path d="M15 8V2" /><path d="M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z" /></>),
  },
  {
    to: "/members",
    label: "Members",
    icon: icon(<><circle cx="9" cy="8" r="4" /><path d="M2 21a7 7 0 0 1 14 0" /><path d="M16 4a4 4 0 0 1 0 8M22 21a7 7 0 0 0-4-6.3" /></>),
  },
  {
    to: "/users",
    label: "Users",
    icon: icon(<><circle cx="10" cy="8" r="4" /><path d="M3 21a7 7 0 0 1 11-5.7" /><path d="m15 19 2 2 4-4" /></>),
  },
  {
    to: "/settings",
    label: "Settings",
    icon: icon(<><path d="M21 4h-7M10 4H3M21 12h-9M8 12H3M21 20h-5M12 20H3M14 2v4M8 10v4M16 18v4" /></>),
  },
];

/** How often the operator's count of waiting accounts refreshes. */
const PENDING_COUNT_MS = 60_000;

/** The number of accounts waiting for the operator's approval; 0 when it does not apply. */
function usePendingCount(enabled: boolean): number {
  const [count, setCount] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    let cancelled = false;
    const load = () =>
      api.listUsers("pending").then(
        (list) => !cancelled && setCount(list.length),
        () => {}, // only a hint: the Users page shows errors
      );
    load();
    const timer = setInterval(load, PENDING_COUNT_MS);
    window.addEventListener(USERS_CHANGED, load);
    return () => {
      cancelled = true;
      clearInterval(timer);
      window.removeEventListener(USERS_CHANGED, load);
    };
  }, [enabled]);
  return enabled ? count : 0;
}

/** Shows which application a user works in, and lets them change it. */
function AppSwitcher() {
  const { memberships, appId, selectApp } = useSession();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  if (memberships.length === 0) return null;
  if (memberships.length === 1) {
    return <p className="mb-3 truncate rounded-md border border-line px-3 py-2 text-[13px] font-medium" title={memberships[0]!.application_name}>{memberships[0]!.application_name}</p>;
  }
  return (
    <select
      aria-label="Application"
      className={`${inputClass} mb-3 font-medium`}
      value={appId}
      onChange={(e) => {
        selectApp(e.target.value);
        navigate(`/${pathname.split("/")[1]}`); // a task or filter of the previous application does not apply
      }}
    >
      {memberships.map((m) => (
        <option key={m.application_id} value={m.application_id}>
          {m.application_name}
        </option>
      ))}
    </select>
  );
}

/** A link with ?application_id= opens that application for a user who is a member of it. */
function useLinkedApp() {
  const { user, memberships, selectApp } = useSession();
  const [params, setParams] = useSearchParams();
  const linked = params.get("application_id");
  useEffect(() => {
    if (!user || linked === null) return;
    if (memberships.some((m) => m.application_id === linked)) selectApp(linked);
    const rest = new URLSearchParams(params);
    rest.delete("application_id");
    setParams(rest, { replace: true });
  }, [user, linked, memberships, selectApp, params, setParams]);
}

export function Layout({ version }: { version?: string }) {
  const { user, memberships, appId } = useSession();
  const { pathname } = useLocation();
  useLinkedApp();
  // Without a sign-in provider there are no users, and the operator's navigation stays as it was.
  const signIn = useAsync(() => (user ? Promise.resolve(null) : api.authProviders()), [!!user]);
  const hasUsers = signIn.status === "ready" && !!signIn.data && signIn.data.providers.length > 0;
  const pending = usePendingCount(hasUsers);
  const [signOutError, setSignOutError] = useState("");

  const nav = NAV.filter((n) => (n.to === "/users" ? hasUsers : n.to === "/members" ? !!user || hasUsers : true));
  const membership = memberships.find((m) => m.application_id === appId);

  return (
    <div className="flex h-full">
      <aside className="flex w-60 shrink-0 flex-col gap-1 border-r border-line bg-surface px-4 py-5">
        <div className="flex items-center gap-2.5 px-2 pb-5">
          <svg width="22" height="22" viewBox="0 0 24 24" fill="none" aria-hidden>
            <circle cx="12" cy="12" r="9" stroke="var(--color-brass)" strokeWidth="2" />
            <path d="M12 7v5l3 2" stroke="var(--color-brass)" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
          <span className="text-[15px] font-semibold">Clockwork</span>
          {version && <span className="font-mono text-[11px] text-fg-3">{version}</span>}
        </div>
        {user && <AppSwitcher />}
        <nav className="flex flex-col gap-1" aria-label="Main">
          {nav.map((n) => (
            <NavLink
              key={n.to}
              to={n.to}
              end={n.to === "/"}
              className={({ isActive }) =>
                `flex h-[34px] items-center gap-2.5 rounded-md px-2.5 text-[13px] transition ${
                  isActive ? "bg-raised font-medium text-fg [&_svg]:text-brass" : "text-fg-2 hover:bg-raised/60 hover:text-fg"
                }`
              }
            >
              {n.icon}
              {n.label}
              {n.to === "/users" && pending > 0 && (
                <span className="ml-auto rounded-full bg-brass px-1.5 font-mono text-[11px] font-medium text-on-accent" aria-label={`${pending} waiting for approval`}>
                  {pending}
                </span>
              )}
            </NavLink>
          ))}
        </nav>
        {user && (
          <div className="mt-auto flex flex-col gap-1 border-t border-line px-2 pt-4 text-[13px]">
            <span className="truncate font-medium">{user.name || user.email}</span>
            <span className="truncate text-xs text-fg-3" title={user.email}>
              {user.email}
            </span>
            {signOutError && (
              <span role="alert" className="text-xs text-danger">
                {signOutError}
              </span>
            )}
            <Button variant="ghost" className="-ml-3.5 self-start" onClick={() => signOut().catch((e: Error) => setSignOutError(e.message))}>
              Sign out
            </Button>
          </div>
        )}
      </aside>
      <main className="min-w-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex max-w-[1200px] flex-col gap-6 px-8 py-7">
          {membership && !membership.application_enabled && (
            <p role="status" className="rounded-md border border-warn/40 bg-warn/10 px-3 py-2 text-sm text-warn">
              The operator has disabled this application. Its tasks are not scheduled, and members can only look at it.
            </p>
          )}
          {user && memberships.length === 0 && pathname !== "/settings" ? (
            <EmptyState title="You are not in any application" body="Ask an owner of an application for an invitation link, or ask the operator of this Clockwork." />
          ) : (
            // Remounted for each application, so no page keeps another one's data.
            <Outlet key={appId} />
          )}
        </div>
      </main>
    </div>
  );
}
