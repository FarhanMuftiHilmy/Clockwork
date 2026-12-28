// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { api, setToken, type Membership, type Meta, type Role, type User } from "./api";
import { browser } from "./pages/SignIn";

const at = "2026-12-20T10:00:00Z";
const ana: User = { id: "usr_ana", provider: "google", email: "ana@example.com", name: "Ana", status: "active", created_at: at, updated_at: at, last_login_at: at };
const ben: User = { ...ana, id: "usr_ben", provider: "github", email: "ben@example.com", name: "Ben" };
const membership = (id: string, role: Role, enabled = true): Membership => ({ application_id: `app_${id}`, application_name: id, application_enabled: enabled, role });
const application = (id: string) => ({ id: `app_${id}`, name: id, description: "", enabled: true, task_count: 0, created_at: at, updated_at: at });
const task = (app: string) => ({
  id: "task_1", application_id: `app_${app}`, name: `${app} task`, description: "", runner: { type: "http", config: { method: "GET", url: "https://example.com" } },
  schedule: null, timeout_seconds: 30, retry: { max_attempts: 1, backoff_initial_seconds: 10, backoff_max_seconds: 300 },
  enabled: true, next_run_at: null, created_at: at, updated_at: at,
});

const meta = (principal: Meta["principal"]): Meta => ({ version: "test", shell_enabled: false, runners: ["http"], principal });
const as = (user: User, ...memberships: Membership[]) => meta({ type: "user", user, memberships });
const operator = meta({ type: "admin" });
const failure = (status: number, code: string, message = code) => ({ status, body: { error: { code, message } } });
const noSession = failure(401, "unauthorized");

type Answer = unknown | ((url: URL) => unknown);
let routes: Record<string, Answer>;
let calls: { route: string; url: URL; headers: Record<string, string>; body: unknown }[];

/** Requests made to a route, such as "GET /tasks". */
const to = (route: string) => calls.filter((c) => c.route === route);

beforeEach(() => {
  localStorage.clear();
  calls = [];
  routes = { "GET /meta": noSession, "GET /auth/providers": { providers: ["github", "google"], signup: "approval" } };
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    const url = new URL(path, "http://localhost");
    const route = `${init.method} ${url.pathname.replace("/api/v1", "")}`;
    calls.push({ route, url, headers: init.headers as Record<string, string>, body: init.body ? JSON.parse(init.body as string) : undefined });
    let answer = routes[route];
    if (typeof answer === "function") answer = answer(url);
    if (answer === undefined) answer = failure(404, "not_found", `no fake answer for ${route}`);
    const failed = (answer as { status?: unknown } | null)?.status;
    if (typeof failed === "number") return new Response(JSON.stringify((answer as { body: unknown }).body), { status: failed });
    return answer === null ? new Response(null, { status: 204 }) : new Response(JSON.stringify(answer));
  });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const open = (path: string) => render(<MemoryRouter initialEntries={[path]}><App /></MemoryRouter>);
const taskList = (url: URL) => ({ tasks: [task(url.searchParams.get("application_id")!.replace("app_", ""))] });

describe("credentials", () => {
  it("sends the admin token only when there is one, so a session cookie can count", async () => {
    routes["GET /meta"] = operator;
    await api.meta();
    expect(calls[0]!.headers).not.toHaveProperty("Authorization");
    setToken("secret");
    await api.meta();
    expect(calls[1]!.headers.Authorization).toBe("Bearer secret");
  });
});

describe("signing in", () => {
  it("offers the configured providers and leaves for the one chosen", async () => {
    routes["POST /auth/google/start"] = { url: "https://accounts.google.com/x" };
    const go = vi.spyOn(browser, "go").mockImplementation(() => {});
    open("/");
    fireEvent.click(await screen.findByRole("button", { name: "Continue with Google" }));
    await waitFor(() => expect(go).toHaveBeenCalledWith("https://accounts.google.com/x"));
    expect(to("POST /auth/google/start")[0]!.body).toEqual({});
    expect(screen.queryByLabelText(/Admin token/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Sign in as operator" }));
    expect(screen.getByLabelText(/Admin token/)).toBeTruthy();
  });

  it("carries an invitation through the sign-in", async () => {
    routes["POST /auth/github/start"] = { url: "https://github.com/x" };
    const go = vi.spyOn(browser, "go").mockImplementation(() => {});
    open("/invite#cwi_abc123");
    fireEvent.click(await screen.findByRole("button", { name: "Continue with GitHub" }));
    await waitFor(() => expect(go).toHaveBeenCalled());
    expect(to("POST /auth/github/start")[0]!.body).toEqual({ invitation: "cwi_abc123" });
  });

  it("explains why a sign-in failed, and never shows an unknown code as it came", async () => {
    open("/?signin_error=invite_only");
    expect((await screen.findByRole("alert")).textContent).toMatch(/need an invitation/);
    cleanup();
    open("/?signin_error=constructor");
    expect((await screen.findByRole("alert")).textContent).toMatch(/did not work/);
  });

  it("asks for the admin token directly when no provider is configured", async () => {
    routes["GET /auth/providers"] = { providers: [], signup: "approval" };
    open("/");
    expect(await screen.findByLabelText(/Admin token/)).toBeTruthy();
    expect(screen.queryByText(/as operator/)).toBeNull();
  });

  it("returns to the sign-in page when a session ends during use", async () => {
    routes["GET /meta"] = as(ana, membership("ana", "owner"));
    routes["GET /tasks"] = () => {
      routes["GET /meta"] = noSession;
      return noSession;
    };
    open("/tasks");
    expect(await screen.findByRole("button", { name: "Continue with Google" })).toBeTruthy();
  });

  it("drops a stored admin token the server no longer accepts", async () => {
    setToken("old");
    open("/");
    expect(await screen.findByRole("button", { name: "Continue with Google" })).toBeTruthy();
    expect(localStorage.getItem("clockwork.adminToken")).toBeNull();
  });
});

describe("a person waiting for approval", () => {
  it("sees only the waiting page, which continues once they are approved", async () => {
    routes["GET /meta"] = as({ ...ana, status: "pending" });
    open("/tasks");
    expect(await screen.findByText("Waiting for approval")).toBeTruthy();
    expect(to("GET /tasks")).toHaveLength(0);

    routes["GET /meta"] = failure(500, "internal"); // a short outage does not end the wait
    fireEvent.focus(window);
    await waitFor(() => expect(to("GET /meta")).toHaveLength(2));
    expect(screen.getByText("Waiting for approval")).toBeTruthy();

    routes["GET /meta"] = as(ana, membership("ana", "owner"));
    routes["GET /tasks"] = taskList;
    fireEvent.focus(window);
    expect(await screen.findByText("ana task")).toBeTruthy();
  });

  it("can accept an invitation, and lands in the application they joined", async () => {
    routes["GET /meta"] = as({ ...ana, status: "pending" });
    routes["POST /invitations/accept"] = () => {
      routes["GET /meta"] = as(ana, membership("first", "owner"), membership("team", "viewer"));
      return null;
    };
    localStorage.setItem("clockwork.application", "app_first");
    open("/invite#cwi_abc123");
    fireEvent.click(await screen.findByRole("button", { name: "Accept invitation" }));
    expect(((await screen.findByLabelText("Application")) as HTMLSelectElement).value).toBe("app_first");
    expect(to("POST /invitations/accept")[0]!.body).toEqual({ token: "cwi_abc123" });
  });
});

describe("a user", () => {
  it("works in one application at a time, and every list asks for that one", async () => {
    routes["GET /meta"] = as(ana, membership("ana", "owner"), membership("team", "editor"));
    routes["GET /tasks"] = taskList;
    open("/tasks");
    expect(await screen.findByText("ana task")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Users" })).toBeNull();

    fireEvent.change(screen.getByLabelText("Application"), { target: { value: "app_team" } });
    expect(await screen.findByText("team task")).toBeTruthy();
    expect(screen.queryByText("ana task")).toBeNull();
    expect(to("GET /tasks").every((c) => c.url.searchParams.has("application_id"))).toBe(true);
    expect(localStorage.getItem("clockwork.application")).toBe("app_team");
  });

  it("asks for their application on every other page too", async () => {
    routes["GET /meta"] = as(ana, membership("ana", "owner"));
    for (const path of ["/", "/executions", "/monitors", "/integrations"]) {
      open(path);
      await waitFor(() => expect(calls.some((c) => ["GET /stats", "GET /executions", "GET /monitors", "GET /applications"].includes(c.route))).toBe(true));
      cleanup();
    }
    for (const c of calls.filter((c) => /^GET \/(tasks|executions|stats|monitors|webhooks)$/.test(c.route))) {
      expect(c.url.searchParams.get("application_id"), c.route).toBe("app_ana");
    }
    expect(to("GET /stats").length * to("GET /executions").length * to("GET /monitors").length).toBeGreaterThan(0);
  });

  it("opens the application a link names", async () => {
    routes["GET /meta"] = as(ana, membership("ana", "owner"), membership("team", "viewer"));
    routes["GET /tasks"] = taskList;
    open("/tasks?application_id=app_team");
    expect(await screen.findByText("team task")).toBeTruthy();
    expect((screen.getByLabelText("Application") as HTMLSelectElement).value).toBe("app_team");
  });

  it.each([
    ["viewer", membership("team", "viewer"), false],
    ["editor", membership("team", "editor"), true],
    ["owner of a disabled application", membership("team", "owner", false), false],
  ])("is offered changes only when allowed: %s", async (_, m, allowed) => {
    routes["GET /meta"] = as(ana, m);
    routes["GET /tasks"] = taskList;
    open("/tasks");
    await screen.findByText("team task");
    for (const name of ["+ New task", "Pause", "Delete"]) expect(!!screen.queryByRole("button", { name }), name).toBe(allowed);
    expect(!!screen.queryByText(/disabled this application/)).toBe(!m.application_enabled);
  });

  it("sees a task read-only as a viewer", async () => {
    routes["GET /meta"] = as(ana, membership("team", "viewer"));
    routes["GET /tasks/task_1"] = task("team");
    open("/tasks/task_1");
    expect(((await screen.findByLabelText("Name")) as HTMLInputElement).matches(":disabled")).toBe(true);
    for (const name of ["Save changes", "Run now", "Delete"]) expect(screen.queryByRole("button", { name }), name).toBeNull();
  });

  it("creates tasks in their own application, never the default one", async () => {
    routes["GET /meta"] = as(ana, membership("ana", "owner"));
    routes["GET /applications"] = { applications: [application("ana")] };
    routes["POST /tasks"] = task("ana");
    open("/tasks/new");
    fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "x" } });
    expect(screen.queryByText(/Shell command/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Create task" }));
    await waitFor(() => expect(to("POST /tasks")[0]?.body).toMatchObject({ application_id: "app_ana" }));
  });

  it("does not see API keys unless they own the application", async () => {
    routes["GET /applications"] = { applications: [application("team")] };
    routes["GET /webhooks"] = { webhooks: [] };
    routes["GET /applications/app_team/keys"] = { keys: [] };
    routes["GET /meta"] = as(ana, membership("team", "editor"));
    open("/integrations");
    expect(await screen.findByText(/Only owners/)).toBeTruthy();
    expect(to("GET /applications/app_team/keys")).toHaveLength(0);
    expect(screen.queryByRole("button", { name: /New application/ })).toBeNull();
    cleanup();
    routes["GET /meta"] = as(ana, membership("team", "owner"));
    open("/integrations");
    expect(await screen.findByRole("button", { name: "Create key" })).toBeTruthy();
  });

  it("is told what to do without any application", async () => {
    routes["GET /meta"] = as(ana);
    open("/");
    expect(await screen.findByText("You are not in any application")).toBeTruthy();
  });

  it("signs out on the server", async () => {
    routes["GET /meta"] = as(ana);
    routes["POST /auth/logout"] = () => {
      routes["GET /meta"] = noSession;
      return null;
    };
    open("/");
    fireEvent.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(await screen.findByRole("button", { name: "Continue with Google" })).toBeTruthy();
    expect(to("POST /auth/logout")).toHaveLength(1);
  });
});

describe("members", () => {
  const members = [ana, ben].map((u) => ({ user_id: u.id, name: u.name, email: u.email, provider: u.provider, role: u === ana ? "owner" : "editor", created_at: at }));
  beforeEach(() => {
    routes["GET /applications/app_team/members"] = { members };
    routes["GET /applications/app_team/invitations"] = { invitations: [] };
  });

  it("lets an owner invite, and remove someone with a reminder about what still works", async () => {
    routes["GET /meta"] = as(ana, membership("team", "owner"));
    routes["POST /applications/app_team/invitations"] = {
      id: "inv_1", application_id: "app_team", role: "editor", invited_by: ana.id, created_at: at, expires_at: at, token: "cwi_x", url: "https://cw.example.com/invite#cwi_x",
    };
    routes["DELETE /applications/app_team/members/usr_ben"] = null;
    open("/members");
    fireEvent.change(await screen.findByLabelText("Role for the invitation"), { target: { value: "editor" } });
    fireEvent.click(screen.getByRole("button", { name: "Create invitation link" }));
    expect(await screen.findByText("https://cw.example.com/invite#cwi_x")).toBeTruthy();
    expect(to("POST /applications/app_team/invitations")[0]!.body).toEqual({ role: "editor" });

    fireEvent.click(await screen.findByRole("button", { name: "Remove" }));
    fireEvent.click(screen.getByRole("button", { name: "Remove member", hidden: true }));
    expect(await screen.findByText(/Ben no longer has access/)).toBeTruthy();
    expect(screen.getByText(/review the API keys/)).toBeTruthy();
  });

  it("shows why the last owner cannot step down", async () => {
    routes["GET /meta"] = as(ana, membership("team", "owner"));
    routes["PATCH /applications/app_team/members/usr_ana"] = failure(409, "last_owner", "an application needs at least one owner");
    open("/members");
    fireEvent.change(await screen.findByLabelText("Role of Ana"), { target: { value: "viewer" } });
    expect((await screen.findByRole("alert")).textContent).toMatch(/at least one owner/);
    expect((screen.getByLabelText("Role of Ana") as HTMLSelectElement).value).toBe("owner");
  });

  it("lets others only look and leave", async () => {
    routes["GET /meta"] = as(ben, membership("team", "editor"));
    open("/members");
    expect(await screen.findByRole("button", { name: "Leave" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
    expect(screen.queryByText("Invitations")).toBeNull();
    expect(to("GET /applications/app_team/invitations")).toHaveLength(0);
  });
});

describe("the operator", () => {
  it("sees how many people wait, and approves one", async () => {
    setToken("secret");
    routes["GET /meta"] = operator;
    let users: User[] = [{ ...ana, status: "pending" }, ben];
    routes["GET /users"] = (url: URL) => ({ users: users.filter((u) => !url.searchParams.get("status") || u.status === url.searchParams.get("status")) });
    routes["GET /invitations"] = { invitations: [] };
    routes["POST /users/usr_ana/approve"] = () => {
      users = [ana, ben];
      return ana;
    };
    open("/users");
    expect(await screen.findByLabelText("1 waiting for approval")).toBeTruthy();
    const row = (await screen.findByText("Ana")).closest("li")!;
    fireEvent.click(within(row).getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(screen.queryByText(/Waiting for approval/)).toBeNull());
    await waitFor(() => expect(screen.queryByLabelText("1 waiting for approval")).toBeNull());
    expect(calls.every((c) => c.headers.Authorization === "Bearer secret")).toBe(true);
  });

  it("keeps the same navigation and unfiltered lists when no provider is configured", async () => {
    setToken("secret");
    routes["GET /meta"] = operator;
    routes["GET /auth/providers"] = { providers: [], signup: "approval" };
    routes["GET /tasks"] = { tasks: [task("ana")] };
    open("/tasks");
    expect(await screen.findByText("ana task")).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Members" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Users" })).toBeNull();
    expect(to("GET /tasks")[0]!.url.searchParams.has("application_id")).toBe(false);
    expect(to("GET /users")).toHaveLength(0);
  });

  it("cannot accept an invitation by mistake", async () => {
    routes["GET /meta"] = operator;
    open("/invite#cwi_abc123");
    expect(await screen.findByText(/signed in as the operator/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Accept invitation" })).toBeNull();
  });
});
