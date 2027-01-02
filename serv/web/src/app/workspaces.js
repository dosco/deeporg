import {
  Activity,
  Bot,
  BookOpenText,
  Brain,
  Code2,
  FileCheck2,
  FileCog,
  FlaskConical,
  Gauge,
  GraduationCap,
  Inbox,
  Library,
  ListTodo,
  MessagesSquare,
  Plug,
  Radar,
  ServerCog,
  Settings2,
  ShieldCheck,
  SquareTerminal,
  UserRound,
  Users,
  Workflow,
} from "@/components/icons";

// Every view carries an icon and one of the palette's five section tones
// (warm, amber, blue, teal, violet), taken from the deeporg.io palette. The rail, the search palette and the
// page header all read them from here, so a view looks the same everywhere.
export const workspaceDefinitions = {
  user: {
    id: "user",
    label: "User",
    description: "Your work",
    icon: UserRound,
    tone: "warm",
    defaultPath: "/user/agent",
    items: [
      { path: "/user/pulse", label: "Pulse", section: "Workspace", layout: "collection", icon: Activity, tone: "teal", requiresCapability: "pulse" },
      { path: "/user/agent", label: "Agent", layout: "canvas", icon: Bot, tone: "warm" },
      { path: "/user/conversations", label: "Conversations", layout: "canvas", icon: MessagesSquare, tone: "warm", requiresCapability: "conversations" },
      { path: "/user/documents", label: "Documents", layout: "canvas", icon: BookOpenText, tone: "teal" },
      { path: "/user/demo", label: "SaaS Ops walkthrough", layout: "collection", icon: GraduationCap, tone: "teal", requiresMRRGuide: true },
      // Shown only when the server offers notifications to this viewer.
      { path: "/user/inbox", label: "Inbox", layout: "collection", icon: Inbox, tone: "amber", requiresAny: ["gj_notification", "gj_review"], count: "notifications" },
      { path: "/user/tasks", label: "Tasks", layout: "collection", icon: ListTodo, tone: "teal" },
      { path: "/user/watches", label: "Watches", layout: "collection", icon: Radar, tone: "blue" },
      { path: "/user/artifacts", label: "Artifacts", layout: "collection", icon: FileCheck2, tone: "violet" },
      { path: "/user/context", label: "Operating context", section: "Agent tools", layout: "collection", icon: Settings2, tone: "teal" },
      { path: "/user/memory", label: "Memory", layout: "collection", icon: Brain, tone: "amber" },
      { path: "/user/bots", label: "Bots", layout: "collection", icon: Users, tone: "blue" },
      { path: "/user/blueprints", label: "Blueprints", layout: "collection", icon: Workflow, tone: "teal", requiresCapability: "gj_artifacts" },
      { path: "/user/skills", label: "Skills", layout: "collection", icon: BookOpenText, tone: "blue" },
      // Shown only when the server signs agents in with an account.
      { path: "/user/connect", label: "Connect", layout: "collection", icon: Plug, tone: "teal", requiresConnect: true },
    ],
  },
  access: {
    id: "access", label: "People & access", description: "Account administration",
    icon: Users, tone: "teal", defaultPath: "/access/overview",
    items: [
      ["overview", "Overview", Gauge], ["people", "People", UserRound], ["teams", "Teams", Users],
      ["profiles", "Access profiles", ShieldCheck], ["sources", "Data sources", ServerCog],
      ["invitations", "Invitations", Inbox], ["temporary", "Temporary access", FileCheck2], ["history", "History", BookOpenText],
    ].map(([id, label, icon]) => ({ path: "/access/" + id, label, icon, tone: "teal", layout: "collection" })),
  },
  admin: {
    id: "admin",
    label: "Admin",
    description: "Server",
    icon: ServerCog,
    tone: "blue",
    defaultPath: "/admin/runtime",
    items: [
      { path: "/admin/runtime", label: "Runtime", layout: "collection", icon: Gauge, tone: "teal" },
      // Shown only to an admin on a server that holds accounts.
      { path: "/admin/setup", label: "Setup", layout: "collection", icon: Settings2, tone: "amber", requiresManage: true },
      { path: "/admin/workbench", label: "Workbench", layout: "canvas", icon: SquareTerminal, tone: "warm" },
      { path: "/admin/catalog", label: "Catalog", layout: "collection", icon: Library, tone: "blue" },
      { path: "/admin/workflows", label: "Workflows", layout: "collection", icon: Workflow, tone: "violet" },
      // Shown only when the server serves its security report. A new install
      // does not: security.read is off by default on an agent server.
      { path: "/admin/security", label: "Security", layout: "collection", icon: ShieldCheck, tone: "warm", requiresCapability: "gj_security" },
      { path: "/admin/code", label: "Code", layout: "document", icon: Code2, tone: "blue" },
      { path: "/admin/config", label: "Config", layout: "document", icon: FileCog, tone: "amber" },
    ],
  },
  trainer: {
    id: "trainer",
    label: "Trainer",
    description: "Evals",
    icon: GraduationCap,
    tone: "amber",
    defaultPath: "/trainer/reports",
    items: [
      { path: "/trainer/reports", label: "Reports", layout: "document", icon: FlaskConical, tone: "amber" },
    ],
  },
};

export const defaultWorkspaceAvailability = ["user", "admin"];

export function homePath(bootstrap) {
  if (workspaceServes(bootstrap, "user", "pulse")) return "/user/pulse";
  if (bootstrap?.mrr_guide) return "/user/demo";
  return workspaceDefinitions.user.defaultPath;
}

export function workspaceIDFromPath(pathname) {
  const candidate = String(pathname || "").split("/").filter(Boolean)[0];
  return workspaceDefinitions[candidate] ? candidate : "user";
}

export function routeDefinition(pathname) {
  for (const workspace of Object.values(workspaceDefinitions)) {
    const item = workspace.items.find((candidate) => pathname.startsWith(candidate.path));
    if (item) {
      return { ...item, workspace };
    }
  }
  return { layout: "collection", workspace: workspaceDefinitions.user };
}

// workspaceServes reports whether the server granted a capability, such as a
// gj_ root, to a workspace. A page asks before it queries a root the server
// may not serve, so it can leave the question out.
export function workspaceServes(bootstrap, workspaceID, capability) {
  const served = (bootstrap?.workspaces || []).find((candidate) => candidate?.id === workspaceID);
  return (served?.capabilities || []).includes(capability);
}

// visibleItems drops items whose capability the server did not grant this
// workspace. With no bootstrap yet, gated items stay hidden.
export function visibleItems(workspace, bootstrap) {
  const served = (bootstrap?.workspaces || []).find((candidate) => candidate?.id === workspace?.id);
  const capabilities = new Set(served?.capabilities || []);
  const unifiedInbox = bootstrap?.directory?.accounts?.some((account) => account.inbox_notifications || account.inbox_reviews);
  const items = (workspace?.items || []).filter((item) =>
    (!item.requiresCapability || capabilities.has(item.requiresCapability)) &&
    (!item.requiresAny || item.requiresAny.some((name) => capabilities.has(name)) || (item.count === "notifications" && unifiedInbox)) &&
    (!item.requiresConnect || Boolean(bootstrap?.connect?.mcp_url)) &&
    (!item.requiresMRRGuide || bootstrap?.mrr_guide) &&
    (!item.requiresManage || Boolean(bootstrap?.manage))
  );
  if (workspace?.id === "user" && items[0] && !items[0].section) {
    items[0] = { ...items[0], section: "Workspace" };
  }
  return items;
}

export function managementAccounts(bootstrap) {
  const directory = bootstrap?.directory;
  if (!directory) return [];
  return directory.can_create ? directory.managed_accounts || [] :
    (directory.accounts || []).filter(item => item.role === "admin");
}

export function availableWorkspaces(bootstrap) {
  const ids = Array.isArray(bootstrap?.workspaces)
    ? bootstrap.workspaces.map((workspace) => workspace?.id).filter(Boolean)
    : defaultWorkspaceAvailability;
  return [...new Set([...ids, ...(managementAccounts(bootstrap).length ? ["access"] : [])])].map((id) => workspaceDefinitions[id]).filter(Boolean);
}

export function commandItems(bootstrap) {
  return availableWorkspaces(bootstrap).flatMap((workspace) =>
    visibleItems(workspace, bootstrap).map((item) => ({ ...item, workspace }))
  );
}
