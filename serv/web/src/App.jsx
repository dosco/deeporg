import React, { Suspense, lazy } from "react";
import { BrowserRouter, useLocation, useNavigate } from "@/app/router";
import { QueryClient, QueryClientProvider } from "@/lib/query";

import Layout from "./components/Layout/Layout";
import { ThemeProvider } from "./components/theme-provider";
import ErrorBoundary from "./ErrorBoundary";
import { LoadingState } from "./components/ui";
import { useConsole } from "./components/Layout/console-context";
import { homePath } from "./app/workspaces";

import Dashboard from "./pages/Dashboard";
import SecurityAudit from "./pages/SecurityAudit";
import CodeInsight from "./pages/CodeInsight";
import ConfigViewer from "./pages/ConfigViewer";

const QueryEditor = lazy(() => import("./pages/QueryEditor"));
const CatalogExplorer = lazy(() => import("./pages/CatalogExplorer"));
const Inbox = lazy(() => import("./pages/Inbox"));
const Pulse = lazy(() => import("./pages/Pulse"));
const Documents = lazy(() => import("./pages/Documents"));
const AgentChat = lazy(() => import("./pages/AgentChat"));
const Conversations = lazy(() => import("./pages/Conversations"));
const MRRGuide = lazy(() => import("./pages/MRRGuide"));
const FirstRoutine = lazy(() => import("./pages/FirstRoutine"));
const MissionControl = lazy(() => import("./pages/MissionControl"));
const OperatingContext = lazy(() => import("./pages/OperatingContext"));
const Memory = lazy(() => import("./pages/Memory"));
const Bots = lazy(() => import("./pages/Bots"));
const Blueprints = lazy(() => import("./pages/Blueprints"));
const Skills = lazy(() => import("./pages/Skills"));
const Connect = lazy(() => import("./pages/Connect"));
const AdminSetup = lazy(() => import("./pages/AdminSetup"));
const PeopleAccess = lazy(() => import("./pages/PeopleAccess"));
const PersonalAccess = lazy(() => import("./pages/PeopleAccess").then(module => ({ default: module.PersonalAccess })));
const Onboarding = lazy(() => import("./pages/Onboarding"));
const EvalReports = lazy(() => import("./pages/EvalReports"));

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30000,
      retry: 1,
    },
  },
});

const App = () => {
  return (
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <BrowserRouter>
            <Layout>
              <Suspense fallback={<LoadingState />}>
                <ConsolePage />
              </Suspense>
            </Layout>
          </BrowserRouter>
        </ThemeProvider>
      </QueryClientProvider>
    </ErrorBoundary>
  );
};

// Layout handles sign-in, setup and approval before rendering the requested page.
const pages = {
  "/connect": <LoadingState />,
  "/invite": <LoadingState />,
  "/invite/account": <LoadingState />,
  "/reset": <LoadingState />,
  "/user/agent": <AgentChat />,
  "/user/conversations": <Conversations />,
  "/user/documents": <Documents />,
  "/user/demo": <MRRGuide />,
  "/user/routines/setup": <FirstRoutine />,
  "/user/inbox": <Inbox />,
  "/user/pulse": <Pulse />,
  "/user/tasks": <MissionControl section="tasks" />,
  "/user/watches": <MissionControl section="watches" />,
  "/user/artifacts": <MissionControl section="annotations" />,
  "/user/context": <OperatingContext />,
  "/user/memory": <Memory />,
  "/user/skills": <Skills />,
  "/user/bots": <Bots />,
  "/user/blueprints": <Blueprints />,
  "/user/connect": <Connect />,
  "/setup/continue": <Onboarding />,
  "/user/access": <PersonalAccess />,
  "/welcome": <PersonalAccess welcome />,
  "/admin/setup": <AdminSetup />,
  "/admin/runtime": <Dashboard />,
  "/admin/workbench": <QueryEditor />,
  "/admin/catalog": <CatalogExplorer />,
  "/admin/workflows": <CatalogExplorer initialKind="workflow" title="Workflows" />,
  "/admin/security": <SecurityAudit />,
  "/admin/code": <CodeInsight />,
  "/admin/config": <ConfigViewer />,
  "/trainer/reports": <EvalReports />,
};

const legacyPaths = {
  "/agent": "/user/agent",
  "/user/personas": "/user/bots",
  "/workbench": "/admin/workbench",
  "/catalog": "/admin/catalog",
  "/schema": "/admin/catalog",
  "/queries": "/admin/catalog",
  "/security": "/admin/security",
  "/code": "/admin/code",
  "/config": "/admin/config",
  "/databases": "/admin/runtime",
};

function missionPath(search) {
  const params = new URLSearchParams(search);
  const tab = params.get("tab");
  params.delete("tab");
  const target = tab === "watches" ? "/user/watches" : tab === "annotations" ? "/user/artifacts" : "/user/tasks";
  return params.size ? target + "?" + params : target;
}

function ConsolePage() {
  const { pathname, search } = useLocation();
  const { bootstrap, isLoading } = useConsole();
  // Catalog and Workflows share a component, but each owns its filters.
  if (/^\/access\/(overview|people|teams|profiles|sources|invitations|temporary|history)$/.test(pathname)) return <PeopleAccess />;
  if (pages[pathname]) return <React.Fragment key={pathname}>{pages[pathname]}</React.Fragment>;
  if (legacyPaths[pathname]) return <Redirect to={legacyPaths[pathname] + search} />;
  if (pathname === "/mission") return <Redirect to={missionPath(search)} />;
  if (isLoading) return <LoadingState />;
  // Keep the root intact through password, token and external sign-in.
  // The authenticated bootstrap decides which home the member can open.
  if ((pathname === "/" || pathname === "/user") && bootstrap?.identity?.sign_in && !bootstrap.mrr_guide) {
    return <p role="status" className="text-sm text-muted-foreground">Sign in to open your workspace.</p>;
  }
  return <Redirect to={homePath(bootstrap)} />;
}

function Redirect({ to }) {
  const navigate = useNavigate();
  React.useEffect(() => navigate(to, { replace: true }), [navigate, to]);
  return null;
}

export default App;
