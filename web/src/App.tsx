import { useCallback, useEffect, useState } from "react";
import { createBrowserRouter, Link, useNavigate, useSearchParams } from "react-router";
import { RouterProvider } from "react-router/dom";
import { api } from "./api/client";
import { Failure, Loading, Rich, usePageTitle } from "./components/basics";
import { Layout } from "./components/Layout";
import { LoginWindow } from "./components/LoginWindow";
import { ConflictPage } from "./pages/ConflictPage";
import { ConflictsPage } from "./pages/ConflictsPage";
import { GraphPage } from "./pages/GraphPage";
import { HistoryPage } from "./pages/HistoryPage";
import { InboxPage } from "./pages/InboxPage";
import { ListPage } from "./pages/ListPage";
import { NotePage } from "./pages/NotePage";
import { ProblemsPage } from "./pages/ProblemsPage";
import { SchemaHistoryPage } from "./pages/SchemaHistoryPage";
import { SchemaPage } from "./pages/SchemaPage";
import { SettingsPage } from "./pages/SettingsPage";
import { HomePage } from "./pages/StartPage";
import { TrashPage } from "./pages/TrashPage";
import { useTexts } from "./preferences";

const router = createBrowserRouter([
  { path: "/login", element: <Login /> },
  {
    element: <Layout />,
    children: [
      { path: "/", element: <HomePage /> },
      { path: "/notes", element: <ListPage /> },
      { path: "/notes/:id", element: <NotePage /> },
      { path: "/notes/:id/history", element: <HistoryPage /> },
      { path: "/notes/:id/graph", element: <GraphPage /> },
      { path: "/inbox", element: <InboxPage /> },
      { path: "/trash", element: <TrashPage /> },
      { path: "/conflicts", element: <ConflictsPage /> },
      { path: "/conflicts/:id", element: <ConflictPage /> },
      { path: "/problems", element: <ProblemsPage /> },
      { path: "/schema", element: <SchemaPage /> },
      { path: "/schema/history", element: <SchemaHistoryPage /> },
      { path: "/settings", element: <SettingsPage /> },

      { path: "*", element: <Unknown /> },
    ],
  },
]);

export function App() {
  return (
    <>
      <RouterProvider router={router} />
      <LoginWindow />
    </>
  );
}

/** The server only shows the pages for a login link if it does not work. */
function Login() {
  const [parameters] = useSearchParams();
  return parameters.has("code") ? <UselessLink /> : <LoginPage />;
}

function UselessLink() {
  const { login } = useTexts();
  usePageTitle(login.uselessLink);
  return (
    <main className="mx-auto mt-[10vh] max-w-md p-4">
      <h1 className="mb-4 flex items-center gap-2 text-xl font-bold">
        <img src="/static/icon.svg" alt="" className="h-7" />
        {login.uselessLink}
      </h1>
      <p className="notice-bad">
        <Rich text={login.uselessLinkHelp} />
      </p>
      <Link to="/login" className="button button-main">
        {login.withPassword}
      </Link>
    </main>
  );
}

/** Asks who the user is, which opens the login window if needed. */
function LoginPage() {
  const navigate = useNavigate();
  const [error, setError] = useState<unknown>(null);
  usePageTitle(useTexts().login.title);
  const enter = useCallback(async () => {
    setError(null);
    try {
      await api.me();
      navigate("/", { replace: true });
    } catch (failure) {
      setError(failure);
    }
  }, [navigate]);
  useEffect(() => {
    void enter();
  }, [enter]);
  return <main className="p-4">{error === null ? <Loading /> : <Failure error={error} onRetry={enter} />}</main>;
}

function Unknown() {
  return <p className="notice-bad">{useTexts().errors.not_found}</p>;
}
