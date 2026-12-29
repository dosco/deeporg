import React from "react";
import { useQuery, useQueryClient } from "@/lib/query";
import { Link, useLocation, useNavigate } from "@/app/router";
import { LogIn, Monitor, Moon, PanelLeftClose, PanelLeftOpen, Search, Sun } from "@/components/icons";

import { availableWorkspaces, commandItems, visibleItems, workspaceDefinitions, workspaceIDFromPath } from "@/app/workspaces";
import { notificationQuery } from "@/services/notifications";
import { cn } from "@/lib/utils";
import {
  operatorIdentityKey,
  useOperatorIdentity,
} from "@/services/identity";
import { Button } from "@/components/ui/button";
import { CommandDialog } from "@/components/ui/command";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { Tooltip } from "@/components/ui/tooltip";
import { useTheme } from "@/components/theme-provider";
import { signInState } from "@/services/session";
import { useConsole } from "./console-context";
import { RailSlot } from "./rail-slot";
import AccountSwitcher from "./AccountSwitcher";
import SignInPanel from "./SignInPanel";
import { BrandMark } from "@/components/brand-mark";

const lastRouteKey = (workspaceID) => `graphjin-console-last-route:${workspaceID}`;

// The rail can fold to icons on wide screens. The choice is kept per browser.
export const RAIL_COLLAPSED_KEY = "deeporg-console-rail-collapsed";

function readRailCollapsed() {
  try {
    return localStorage.getItem(RAIL_COLLAPSED_KEY) === "1";
  } catch {
    return false;
  }
}

// RailTip names an icon when the rail is folded and its label is hidden.
function RailTip({ collapsed, label, children }) {
  return <Tooltip side="right" label={collapsed ? label : null}>{children}</Tooltip>;
}

function useMediaQuery(query) {
  const [wide, setWide] = React.useState(() => window.matchMedia?.(query).matches ?? false);
  React.useEffect(() => {
    const media = window.matchMedia?.(query);
    if (!media) return undefined;
    const onChange = (event) => setWide(event.matches);
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, [query]);
  return wide;
}

const Header = () => {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const location = useLocation();
  const { bootstrap } = useConsole();
  const { theme, setTheme } = useTheme();
  const identity = useOperatorIdentity();
  const [identityOpen, setIdentityOpen] = React.useState(false);
  const [commandOpen, setCommandOpen] = React.useState(false);
  const [collapsed, setCollapsed] = React.useState(readRailCollapsed);
  const wide = useMediaQuery("(min-width: 768px)");
  // Use the existing Chats sheet when there is no room below the destinations.
  const tall = useMediaQuery("(min-height: 54rem)");
  const workspaceID = workspaceIDFromPath(location.pathname);
  const workspace = workspaceDefinitions[workspaceID];
  const workspaces = availableWorkspaces(bootstrap);
  // A workspace reached by URL still gets its tab, so the nav always shows where you are.
  const workspaceTabs = workspace && !workspaces.some((item) => item.id === workspace.id) ? [...workspaces, workspace] : workspaces;
  const scopeLabel = bootstrap?.scope?.environment || bootstrap?.scope?.source || "local";
  const session = signInState(bootstrap);
  const promptedSignIn = React.useRef(false);
  const guideSignIn = bootstrap?.mrr_guide && ["/", "/user/demo"].includes(location.pathname);
  const navItems = visibleItems(workspace, bootstrap);
  const notificationsOn = bootstrap?.directory
    ? bootstrap.directory.accounts?.some((account) => account.inbox_notifications)
    : navItems.some((item) => item.count === "notifications");
  const notices = useQuery(notificationQuery(bootstrap, operatorIdentityKey(identity), notificationsOn, location.pathname === "/user/inbox"));
  const unseenCount = notices.data?.unseen_count ?? 0;

  React.useEffect(() => {
    if (workspaceDefinitions[workspaceID]) {
      localStorage.setItem(lastRouteKey(workspaceID), `${location.pathname}${location.search}`);
    }
  }, [location.pathname, location.search, workspaceID]);

  // Keep the first destinations stable on phones. The rest are a labelled
  // tap away, including the active page when opened from a deep link.
  const [moreOpen, setMoreOpen] = React.useState(false);
  const hasMore = !wide && navItems.length > 4;
  const primaryItems = hasMore ? navItems.slice(0, 3) : navItems;
  const currentInMore = hasMore && navItems.slice(3).some(item => location.pathname.startsWith(item.path));
  React.useEffect(() => setMoreOpen(false), [wide, location.pathname]);

  // A JWT-only server shows nothing until the console has a session, so ask
  // once instead of leaving every page to fail with 401.
  React.useEffect(() => {
    if (session.required && !session.signedIn && !guideSignIn && !promptedSignIn.current) {
      promptedSignIn.current = true;
      setIdentityOpen(true);
    }
  }, [session.required, session.signedIn, guideSignIn]);

  React.useEffect(() => {
    const handleKeyDown = (event) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setCommandOpen((open) => !open);
      }
      if ((event.metaKey || event.ctrlKey) && event.key === "\\") {
        event.preventDefault();
        toggleRail();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, []);

  function toggleRail() {
    setCollapsed((current) => {
      const next = !current;
      try {
        localStorage.setItem(RAIL_COLLAPSED_KEY, next ? "1" : "0");
      } catch {
        // Storage can be refused; the rail still folds for this page.
      }
      return next;
    });
  }

  function switchWorkspace(target) {
    const stored = localStorage.getItem(lastRouteKey(target.id));
    // A saved destination may have disappeared after an upgrade or access change.
    const path = stored?.split(/[?#]/, 1)[0];
    const valid = target.id === "admin"
      ? visibleItems(target, bootstrap).some(item => item.path === path)
      : path?.startsWith(`/${target.id}/`);
    navigate(valid ? stored : target.defaultPath);
  }

  function sessionChanged() {
    // Every cached query belongs to the previous identity.
    queryClient.clear();
    window.location.reload();
  }

  const identityLabel = session.required
    ? (session.signedIn ? session.name : "Sign in")
    : (identity.userId || bootstrap?.identity?.role || "Identity");
  const identityDetail = [
    session.required ? (session.signedIn ? session.role || bootstrap?.identity?.role : "signed out") : (identity.role || bootstrap?.identity?.role),
    scopeLabel,
  ].filter(Boolean).join(" · ");

  const themeOptions = [
    { value: "dark", label: "Dark", icon: Moon },
    { value: "light", label: "Light", icon: Sun },
    { value: "system", label: "System", icon: Monitor },
  ];

  // One rail serves every width: a top bar with a bottom tab bar on phones,
  // and a labelled rail from md up. Each view keeps its own icon and colour,
  // so the rail, the search palette and the page header agree.
  const cycleTheme = () => {
    const order = themeOptions.map((option) => option.value);
    setTheme(order[(order.indexOf(theme) + 1) % order.length]);
  };
  const currentTheme = themeOptions.find((option) => option.value === theme) || themeOptions[0];
  const hideWhenFolded = collapsed ? "md:sr-only" : "";

  return (
    <header
      data-collapsed={collapsed ? "true" : undefined}
      className={cn(
        "sticky top-0 z-40 flex h-16 min-w-0 shrink-0 items-center gap-2 bg-card px-(--gutter) transition-[width] duration-200 max-md:border-b",
        "md:flex-col md:items-stretch md:gap-0 md:self-start md:overflow-y-auto md:overscroll-contain md:py-4",
        location.pathname === "/user/documents" ? "md:h-dvh" : "md:top-4 md:my-4 md:ml-4 md:h-[calc(100dvh-2rem)] md:soft-card",
        collapsed ? "md:w-16 md:px-3" : "md:w-56 md:px-3 xl:w-60"
      )}
    >
      <Link
        to={workspace?.defaultPath || "/user/agent"}
        className={cn("group flex h-10 shrink-0 items-center gap-2.5", collapsed ? "md:justify-center" : "md:px-2.5")}
        aria-label="DeepORG console home"
      >
        <BrandMark />
        <span className={cn("font-display text-[1.18rem] font-bold leading-none tracking-[-0.035em]", collapsed && "md:hidden")}>DeepORG</span>
      </Link>

      <AccountSwitcher collapsed={collapsed} />

      {/* The switch lives in the expanded rail only. Phones and a folded rail
          leave it out; on a phone it is in the account sheet instead. */}
      <div role="group" aria-label="Workspace" className={cn("hidden items-center gap-4 md:mt-4 md:shrink-0 md:px-2.5", !collapsed && "md:flex")}>
          {workspaceTabs.map((item) => {
            const current = item.id === workspaceID;
            const Icon = item.icon;
            return (
              <button
                key={item.id}
                type="button"
                data-tone={item.tone}
                aria-current={current ? "page" : undefined}
                title={item.description}
                onClick={() => switchWorkspace(item)}
                className={cn(
                  "relative flex items-center gap-1.5 py-2 text-xs font-semibold transition-colors",
                  "after:absolute after:inset-x-0 after:bottom-0 after:h-0.5",
                  current ? "text-foreground after:bg-brand" : "text-muted-foreground hover:text-foreground after:bg-transparent"
                )}
              >
                {Icon && <Icon aria-hidden="true" className={cn("size-3.5", current && "text-[var(--tone)]")} />}
                <span>{item.label}</span>
              </button>
            );
          })}
      </div>

      <div className="contents md:-mx-1 md:my-2 md:flex md:min-h-12 md:flex-1 md:flex-col md:overflow-y-auto md:overscroll-contain md:p-1">
        <nav
          className="fixed inset-x-0 bottom-0 z-40 flex h-(--chrome-bottom) shrink-0 items-stretch gap-1 bg-card p-2 pb-[calc(0.5rem+env(safe-area-inset-bottom))] max-md:border-t md:static md:h-auto md:flex-col md:p-0 md:[@media(max-height:48rem)]:gap-0.5"
          aria-label={`${workspace?.label || "Console"} workspace`}
        >
          {primaryItems.map((item) => {
            const active = location.pathname.startsWith(item.path);
            const Icon = item.icon;
            const showCount = item.count === "notifications" && unseenCount > 0;
            return (
              <RailTip key={item.path} collapsed={collapsed && wide} label={showCount ? `${item.label} · ${unseenCount} unseen` : item.label}>
              <Link
                to={item.path}
                data-tone={item.tone}
                aria-current={active ? "page" : undefined}
                className={cn(
                  "group relative flex min-w-0 flex-1 flex-col items-center justify-center gap-0.5 rounded-xl text-[0.6875rem] font-medium transition-colors hover:text-foreground",
                  "md:flex-none md:flex-row md:gap-3 md:py-2 md:[@media(max-height:48rem)]:py-1.5 md:text-[0.9375rem]",
                  collapsed ? "md:mx-auto md:size-10 md:justify-center md:px-0" : "md:justify-start md:px-2.5",
                  active ? "text-heading bg-[color-mix(in_srgb,var(--tone)_14%,transparent)]" : "text-muted-foreground md:hover:bg-accent"
                )}
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    "relative grid h-6 w-10 shrink-0 place-items-center rounded-full text-[var(--tone)] transition-[opacity,background-color] md:w-6",
                    !active && "opacity-80 group-hover:opacity-100"
                  )}
                >
                  {Icon && <Icon className="size-[1.0625rem]" strokeWidth={1.9} />}
                  {showCount && <span className={cn("absolute -right-1 -top-1 size-2 rounded-full bg-brand ring-2 ring-background", !collapsed && "md:hidden")} />}
                </span>
                <span className={cn("max-w-full truncate", hideWhenFolded)}>
                  {!wide && item.path === "/user/demo" ? <><span aria-hidden="true">Demo</span><span className="sr-only">{item.label}</span></> : item.label}
                </span>
                {showCount && (
                  <span className={cn("ml-auto hidden min-w-5 rounded-full bg-accent px-1.5 text-center font-mono text-[0.6875rem] font-semibold leading-5 text-foreground", collapsed ? "sr-only" : "md:inline")} aria-label={`${unseenCount} unseen`}>{unseenCount}</span>
                )}
              </Link>
              </RailTip>
            );
          })}
          {hasMore && (
            <Sheet open={moreOpen} onOpenChange={setMoreOpen}>
              <SheetTrigger className={cn("min-w-0 flex-1 rounded-xl text-sm font-medium hover:bg-accent", currentInMore ? "bg-accent text-heading" : "text-muted-foreground")}>
                More
              </SheetTrigger>
              <SheetContent side="bottom" className="max-h-[85dvh]">
                <SheetHeader>
                  <SheetTitle>{workspace.label} workspace</SheetTitle>
                  <SheetDescription className="sr-only">Choose a view</SheetDescription>
                </SheetHeader>
                <nav aria-label="All views" className="mt-3 grid grid-cols-1 gap-1">
                  {navItems.map(item => {
                    const Icon = item.icon;
                    const current = location.pathname.startsWith(item.path);
                    return (
                      <Link key={item.path} to={item.path} data-tone={item.tone}
                        aria-current={current ? "page" : undefined} onClick={() => setMoreOpen(false)}
                        className="flex min-h-(--target) items-center gap-3 rounded-xl px-3 hover:bg-accent aria-[current=page]:bg-[color-mix(in_srgb,var(--tone)_14%,transparent)]">
                        <Icon aria-hidden="true" className="size-4 text-[var(--tone)]" />
                        {item.label}
                        {item.count === "notifications" && unseenCount > 0 && <span className="ml-auto text-brand">{unseenCount} unseen</span>}
                      </Link>
                    );
                  })}
                </nav>
              </SheetContent>
            </Sheet>
          )}
        </nav>

        {!collapsed && wide && tall && <RailSlot className="mt-4 hidden shrink-0 border-t pt-3 md:block md:empty:hidden" />}
      </div>

      <div className={cn("ml-auto flex items-center gap-1 shrink-0 md:ml-0 md:mt-auto md:flex-col md:gap-1 md:border-t md:pt-2", collapsed ? "md:items-center" : "md:items-stretch")}>
        <RailTip collapsed={collapsed && wide} label="Search · ⌘K">
        <button
          type="button"
          onClick={() => setCommandOpen(true)}
          className={cn("flex min-h-10 items-center gap-3 rounded-xl p-2 text-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground", collapsed ? "md:justify-center md:px-3" : "md:px-3.5")}
          aria-label="Search console" aria-haspopup="dialog" aria-expanded={commandOpen}
        >
          <Search className="size-4" aria-hidden="true" />
          <span className={cn("hidden", !collapsed && "md:inline")}>Search</span>
          <kbd aria-hidden="true" className={cn("ml-auto hidden font-mono text-[0.6875rem]", !collapsed && "md:inline")}>⌘K</kbd>
        </button>
        </RailTip>

        <RailTip collapsed={collapsed && wide} label={collapsed ? "Expand menu · ⌘\\" : ""}>
        <button
          type="button"
          onClick={toggleRail}
          aria-label={collapsed ? "Expand menu" : "Collapse menu"}
          aria-expanded={!collapsed}
          className={cn("hidden min-h-10 items-center gap-3 rounded-xl text-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground md:flex", collapsed ? "md:justify-center md:px-3" : "md:px-3.5")}
        >
          {collapsed ? <PanelLeftOpen aria-hidden="true" className="size-4" /> : <PanelLeftClose aria-hidden="true" className="size-4" />}
          <span className={cn(collapsed && "md:hidden")}>Collapse</span>
          <kbd aria-hidden="true" className={cn("ml-auto font-mono text-[0.6875rem]", collapsed && "md:hidden")}>{"⌘\\"}</kbd>
        </button>
        </RailTip>

        {collapsed && (
          <RailTip collapsed label={`${currentTheme.label} theme`}>
            <button type="button" onClick={cycleTheme} aria-label={`Theme: ${currentTheme.label}. Change theme`} className="hidden size-10 items-center justify-center rounded-xl text-brand transition-colors hover:bg-accent hover:text-foreground md:flex">
              <currentTheme.icon aria-hidden="true" className="size-4" />
            </button>
          </RailTip>
        )}

        <div role="radiogroup" aria-label="Appearance" className={cn("hidden items-center gap-1 md:px-1", !collapsed && "md:flex")}>
          {themeOptions.map(({ value, label, icon: Icon }) => (
            <button
              key={value}
              type="button"
              role="radio"
              aria-checked={theme === value}
              aria-label={`${label} theme`}
              title={`${label} theme`}
              onClick={() => setTheme(value)}
              className={cn(
                "flex size-9 items-center justify-center rounded-xl transition-colors hover:bg-accent",
                theme === value ? "bg-accent text-brand" : "text-muted-foreground hover:text-foreground"
              )}
            >
              <Icon aria-hidden="true" className="size-3.5" />
            </button>
          ))}
        </div>

        <Sheet open={identityOpen} onOpenChange={setIdentityOpen}>
          <SheetTrigger
            type="button"
            className={cn("group flex min-w-0 items-center gap-2.5 p-1 text-left [&:hover_.identity-name]:text-brand", collapsed ? "md:justify-center md:px-0" : "md:px-1.5")}
            aria-label={session.required
              ? (session.signedIn ? `Signed in as ${session.name}` : "Sign in")
              : identityLabel}
          >
            <Avatar label={session.required && !session.signedIn ? "" : identityLabel} />
            <span className={cn("hidden min-w-0", !collapsed && "md:grid")}>
              <span className="identity-name truncate text-sm font-bold transition-colors">{identityLabel}</span>
              <span className="truncate font-mono text-[0.6875rem] text-muted-foreground">{identityDetail}</span>
            </span>
          </SheetTrigger>
          <SheetContent side="right" className="grid w-[min(92vw,26rem)] grid-cols-1 grid-rows-[auto_1fr] sm:w-[26rem]">
            <SheetHeader>
              <SheetTitle>{session.required ? (session.signedIn ? "Session" : "Sign in") : "Identity"}</SheetTitle>
              <SheetDescription className="sr-only">Your console session on this server.</SheetDescription>
            </SheetHeader>
            {session.required && <SignInPanel state={session} onChange={sessionChanged} />}
            {/* Phones have no rail, so the workspace switch and appearance live in the session sheet there. */}
            {workspaceTabs.length > 1 && (
              <div role="group" aria-label="Switch workspace" className="grid grid-cols-2 gap-2 self-end border-t pt-4 md:hidden">
                {workspaceTabs.map((item) => {
                  const current = item.id === workspaceID;
                  const Icon = item.icon;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      data-tone={item.tone}
                      aria-current={current ? "page" : undefined}
                      onClick={() => { setIdentityOpen(false); switchWorkspace(item); }}
                      className={cn(
                        "flex items-center justify-center gap-2 rounded-full px-3 py-2.5 text-sm font-medium transition-colors",
                        current ? "bg-[color-mix(in_srgb,var(--tone)_14%,transparent)] text-heading" : "bg-accent text-muted-foreground hover:text-foreground",
                      )}
                    >
                      {Icon && <Icon aria-hidden="true" className="size-4 text-[var(--tone)]" />}
                      {item.label}
                    </button>
                  );
                })}
              </div>
            )}
            <div role="radiogroup" aria-label="Appearance" className="flex flex-wrap items-center gap-1 self-end border-t pt-4 md:hidden">
              {themeOptions.map(({ value, label, icon: Icon }) => (
                <button key={value} type="button" role="radio" aria-checked={theme === value} onClick={() => setTheme(value)} className={cn("flex min-h-11 items-center gap-1.5 px-2 text-xs font-medium", theme === value ? "text-foreground underline decoration-brand underline-offset-4" : "text-muted-foreground")}>
                  <Icon aria-hidden="true" className="size-3.5" />
                  {label}
                </button>
              ))}
            </div>
          </SheetContent>
        </Sheet>
      </div>

      {commandOpen && <CommandDialog onDismiss={() => setCommandOpen(false)} items={[
        ...commandItems(bootstrap).map(item => ({
          group: item.workspace.label, label: item.label, icon: item.icon, tone: item.tone,
          current: location.pathname.startsWith(item.path), run: () => navigate(item.path),
        })),
        {
          group: "Actions", label: session.required ? "Session" : "Identity", hint: "Settings",
          icon: LogIn, tone: "warm", run: () => setIdentityOpen(true),
        },
        {
          group: "Actions", label: collapsed ? "Expand menu" : "Collapse menu", hint: "⌘\\",
          icon: collapsed ? PanelLeftOpen : PanelLeftClose, tone: "violet", run: toggleRail,
        },
        {
          group: "Actions", label: "Toggle theme", hint: theme, icon: theme === "dark" ? Sun : Moon,
          tone: "amber", run: () => setTheme(theme === "dark" ? "light" : "dark"),
        },
      ]} />}
    </header>
  );
};

// Avatar shows the operator's initials, or a sign-in arrow when signed out.
function Avatar({ label }) {
  const initials = String(label || "")
    .split(/[\s._@-]+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase())
    .join("");
  return (
    <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-full bg-secondary text-[0.75rem] font-semibold tracking-[0.02em] text-foreground shadow-[inset_0_0_0_1px_var(--border)]">
      {initials || <LogIn className="size-3.5" />}
    </span>
  );
}

export default Header;
