import { Route, Routes, useLocation } from "react-router-dom";
import { api, ApiError } from "./api";
import { useAsync, useAuthVersion } from "./hooks";
import { Layout } from "./Layout";
import { Dashboard } from "./pages/Dashboard";
import { Executions } from "./pages/Executions";
import { Integrations } from "./pages/Integrations";
import { Invite, invitationToken } from "./pages/Invite";
import { Members } from "./pages/Members";
import { Monitors } from "./pages/Monitors";
import { Settings } from "./pages/Other";
import { Pending } from "./pages/Pending";
import { SignIn } from "./pages/SignIn";
import { TaskForm } from "./pages/TaskForm";
import { Tasks } from "./pages/Tasks";
import { Users } from "./pages/Users";
import { SessionProvider } from "./session";
import { EmptyState, ErrorState, Spinner } from "./ui";

/** Asks the server who is signed in, and shows the sign-in page, the waiting page or the app. */
export function App() {
  const version = useAuthVersion();
  const meta = useAsync(() => api.meta(), [version]);
  const location = useLocation();
  const inviting = location.pathname === "/invite";
  const token = inviting ? invitationToken(location.hash) : "";

  if (meta.status === "loading") return <Spinner />;
  if (meta.status === "error") {
    if (meta.error instanceof ApiError && meta.error.status === 401) return <SignIn invitation={token || undefined} />;
    return <ErrorState error={meta.error} onRetry={meta.reload} />;
  }

  const { principal } = meta.data;
  if (inviting) return <Invite token={token} principal={principal} onAccepted={meta.reload} />;
  if (principal.type === "user" && principal.user.status === "pending") return <Pending user={principal.user} onChange={meta.reload} />;

  return (
    <SessionProvider principal={principal} reload={meta.reload}>
      <Routes>
        <Route element={<Layout version={meta.data.version} />}>
          <Route index element={<Dashboard />} />
          <Route path="tasks" element={<Tasks />} />
          <Route path="tasks/new" element={<TaskForm />} />
          <Route path="tasks/:id" element={<TaskForm />} />
          <Route path="executions" element={<Executions />} />
          <Route path="monitors" element={<Monitors />} />
          <Route path="integrations" element={<Integrations />} />
          <Route path="members" element={<Members />} />
          {principal.type !== "user" && <Route path="users" element={<Users />} />}
          <Route path="settings" element={<Settings />} />
          <Route path="*" element={<EmptyState title="Page not found" body="There is nothing at this address." />} />
        </Route>
      </Routes>
    </SessionProvider>
  );
}
