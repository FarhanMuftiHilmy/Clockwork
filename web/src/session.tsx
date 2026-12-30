import { createContext, useContext, useMemo, useState, type ReactNode } from "react";
import { api, authChanged, DEFAULT_APP_ID, getToken, setToken, type Membership, type Meta, type User } from "./api";

/**
 * Who is signed in, and what the UI offers them. Hiding a button is only a
 * convenience: the server makes the decision on every request.
 */
export interface Session {
  /** Undefined for the operator, who signs in with the admin token and sees every application. */
  user?: User;
  memberships: Membership[];
  /** The application a user is working in; "" for the operator, or for a user without any. */
  appId: string;
  selectApp: (id: string) => void;
  /** The application new things belong to unless the operator picks another. */
  defaultAppId: string;
  canWrite: (appId: string) => boolean;
  canManage: (appId: string) => boolean;
  /** Asks the server again who is signed in, after a change to one's own access. */
  reload: () => void;
}

const operator: Session = {
  memberships: [],
  appId: "",
  selectApp: () => {},
  defaultAppId: DEFAULT_APP_ID,
  canWrite: () => true,
  canManage: () => true,
  reload: () => {},
};

const Context = createContext<Session>(operator);
export const useSession = () => useContext(Context);

const APP_KEY = "clockwork.application";

function storedApp(): string {
  try {
    return localStorage.getItem(APP_KEY) ?? "";
  } catch {
    return "";
  }
}

/** Remembers the application a user works in, in this browser. */
export function storeApp(id: string): void {
  try {
    localStorage.setItem(APP_KEY, id);
  } catch {
    /* storage unavailable: the choice lasts for this page load */
  }
}

export function SessionProvider({ principal, reload, children }: { principal: Meta["principal"]; reload: () => void; children: ReactNode }) {
  const [selected, setSelected] = useState(storedApp);
  const session = useMemo<Session>(() => {
    if (principal.type !== "user") return { ...operator, reload };
    const { user, memberships } = principal;
    const of = (id: string) => memberships.find((m) => m.application_id === id);
    const appId = (of(selected) ?? memberships[0])?.application_id ?? "";
    return {
      user,
      memberships,
      appId,
      selectApp: (id) => {
        storeApp(id);
        setSelected(id);
      },
      defaultAppId: appId,
      // Members of a disabled application can only read.
      canWrite: (id) => {
        const m = of(id);
        return !!m && m.application_enabled && m.role !== "viewer";
      },
      canManage: (id) => {
        const m = of(id);
        return !!m && m.application_enabled && m.role === "owner";
      },
      reload,
    };
  }, [principal, selected, reload]);
  return <Context.Provider value={session}>{children}</Context.Provider>;
}

/** Signs out the operator (forgets the token) or the user (ends the session on the server). */
export async function signOut(): Promise<void> {
  if (getToken()) {
    setToken("");
    return;
  }
  await api.logout();
  authChanged();
}
