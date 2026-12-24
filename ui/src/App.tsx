import { useCallback, useEffect, useRef, useState } from "react";
import {
  BarChart3,
  Globe,
  HardDriveDownload,
  Inbox,
  LifeBuoy,
  LogOut,
  Menu,
  Moon,
  Plug,
  Sun,
  X,
} from "lucide-react";
import { ACCOUNT_EMAIL, api, pb, type ConnectionState } from "./api";
import Brand from "./Brand";
import SignIn from "./SignIn";
import { AppToastRegion, Button } from "./components/ui/primitives";
import type { WorkspaceInfo } from "./sites/types";
import { OverviewView } from "./features/OverviewView";
import { InboxView } from "./features/InboxView";
import { SiteView } from "./features/SiteView";
import { ConnectView, type ConnectTab } from "./features/ConnectView";
import { BackupsDialog } from "./features/BackupsDialog";
import {
  browserNavigation,
  isDropCallbackHash,
  isSigninHash,
  oauthTargetFromHash,
  takeDropReturn,
} from "./oauthReturn";
import { parseRoute, routeToHash, type AppRoute } from "./routes";

const COLOR_SCHEME_KEY = "pocketcontext.sites.color-scheme";

function getInitialScheme(): "light" | "dark" {
  if (typeof window === "undefined") return "light";
  const saved = window.localStorage.getItem(COLOR_SCHEME_KEY);
  if (saved === "dark" || saved === "light") return saved;
  return window.matchMedia?.("(prefers-color-scheme: dark)").matches
    ? "dark"
    : "light";
}

function currentHash(): string {
  return typeof window === "undefined" ? "" : window.location.hash;
}

export default function App() {
  const [signedIn, setSignedIn] = useState(pb.authStore.isValid);
  const [hash, setHash] = useState<string>(currentHash);
  const [scheme, setScheme] = useState<"light" | "dark">(getInitialScheme);
  const [workspace, setWorkspace] = useState<WorkspaceInfo | null>(null);
  const [connection, setConnection] = useState<ConnectionState>({
    kind: "checking",
  });
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [backupsOpen, setBackupsOpen] = useState(false);
  const [connectTab, setConnectTab] = useState<ConnectTab>("general");
  const drawerCloseRef = useRef<HTMLButtonElement>(null);

  const signinHash = isSigninHash(hash) ? hash : "";
  const oauthTarget = signinHash ? oauthTargetFromHash(signinHash) : null;
  const route = parseRoute(hash);

  const navigate = useCallback((next: AppRoute, options?: { replace?: boolean }) => {
    const nextHash = routeToHash(next);
    setDrawerOpen(false);
    if (window.location.hash !== nextHash) {
      const nextUrl = window.location.pathname + window.location.search + nextHash;
      if (options?.replace) {
        window.history.replaceState(null, "", nextUrl);
      } else {
        window.history.pushState(null, "", nextUrl);
      }
    }
    setHash(nextHash);
  }, []);

  useEffect(() => {
    const syncHash = () => setHash(window.location.hash);
    window.addEventListener("popstate", syncHash);
    window.addEventListener("hashchange", syncHash);
    return () => {
      window.removeEventListener("popstate", syncHash);
      window.removeEventListener("hashchange", syncHash);
    };
  }, []);

  useEffect(() => {
    setDrawerOpen(false);
  }, [hash]);

  useEffect(() => {
    if (!drawerOpen) return;
    drawerCloseRef.current?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setDrawerOpen(false);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [drawerOpen]);

  useEffect(() => {
    if (!signedIn) return;
    const cleanDropCallbackHash = () => {
      if (!isDropCallbackHash(window.location.hash)) return;
      const nextHash = takeDropReturn() || "#/";
      window.history.replaceState(
        null,
        "",
        window.location.pathname + window.location.search + nextHash,
      );
      setHash(nextHash);
    };
    cleanDropCallbackHash();
    window.addEventListener("hashchange", cleanDropCallbackHash);
    return () => {
      window.removeEventListener("hashchange", cleanDropCallbackHash);
    };
  }, [signedIn]);

  useEffect(() => {
    if (!signinHash || oauthTarget) return;
    window.history.replaceState(
      null,
      "",
      window.location.pathname + window.location.search,
    );
    setHash("");
  }, [signinHash, oauthTarget]);

  useEffect(() => {
    if (!oauthTarget || !signedIn) return;
    let active = true;
    void api
      .refreshSession()
      .then(() => {
        if (active) browserNavigation.replace(oauthTarget);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [oauthTarget, signedIn]);

  useEffect(() => {
    document.documentElement.dataset.colorScheme = scheme;
    try {
      window.localStorage.setItem(COLOR_SCHEME_KEY, scheme);
    } catch {
      // ignore
    }
  }, [scheme]);

  useEffect(() => {
    return pb.authStore.onChange(() => {
      setSignedIn(pb.authStore.isValid);
    });
  }, []);

  const loadWorkspace = useCallback(async () => {
    if (!pb.authStore.isValid) return;
    try {
      const info = await api.readWorkspaceInfo();
      setWorkspace(info);
    } catch {
      // handled by authStore on 401
    }
  }, []);

  const checkConnection = useCallback(async () => {
    setConnection({ kind: "checking" });
    try {
      setConnection(await api.connection());
    } catch {
      setConnection({ kind: "unknown" });
    }
  }, []);

  useEffect(() => {
    if (!signedIn) return;
    void loadWorkspace();
    void checkConnection();
  }, [signedIn, loadWorkspace, checkConnection]);

  if (!signedIn) {
    return (
      <>
        <SignIn
          oauthReturn={Boolean(oauthTarget)}
          onHashRestored={setHash}
        />
        <AppToastRegion />
      </>
    );
  }

  const unreadSubmissions = workspace?.unread_submissions || 0;
  const rawEmail = pb.authStore.record?.email;
  const accountEmail =
    typeof rawEmail === "string" && rawEmail && rawEmail !== ACCOUNT_EMAIL
      ? rawEmail
      : "";
  const themeLabel =
    scheme === "dark" ? "Switch to light theme" : "Switch to dark theme";
  const toggleScheme = () =>
    setScheme((s) => (s === "dark" ? "light" : "dark"));

  const navItems: {
    id: AppRoute;
    label: string;
    icon: typeof BarChart3;
    badge?: number;
  }[] = [
    { id: "overview", label: "Overview", icon: BarChart3 },
    {
      id: "inbox",
      label: "Inbox",
      icon: Inbox,
      badge: unreadSubmissions,
    },
    { id: "site", label: "Site", icon: Globe },
    { id: "connect", label: "Connect & Settings", icon: Plug },
  ];

  const renderBrandButton = () => (
    <button
      type="button"
      onClick={() => navigate("overview")}
      aria-label="PocketContext Sites home"
      className="text-left bg-transparent border-0 p-0 cursor-pointer rounded-lg hover:opacity-85 transition-opacity focus-visible:outline-2 focus-visible:outline-[var(--pc-accent)] focus-visible:outline-offset-2"
    >
      <Brand />
    </button>
  );

  const renderNav = () => (
    <nav className="flex flex-col gap-1">
      {navItems.map((item) => {
        const Icon = item.icon;
        const active = route === item.id;
        return (
          <button
            key={item.id}
            type="button"
            aria-current={active ? "page" : undefined}
            onClick={() => navigate(item.id)}
            className={`flex items-center justify-between gap-2.5 rounded-lg px-3 py-2 text-sm font-medium transition ${
              active
                ? "bg-[var(--pc-accent)]/12 text-[var(--pc-accent)]"
                : "text-[var(--pc-text-muted)] hover:bg-[var(--pc-surface-subtle)] hover:text-[var(--pc-text)]"
            }`}
          >
            <span className="flex items-center gap-2.5">
              <Icon size={16} aria-hidden="true" />
              {item.label}
            </span>
            {item.badge && item.badge > 0 ? (
              <span className="rounded-full bg-[var(--pc-accent)] px-1.5 py-0.5 text-[10px] font-bold text-[var(--pc-accent-text)]">
                {item.badge}
              </span>
            ) : null}
          </button>
        );
      })}
    </nav>
  );

  const handleSignOut = () => {
    setDrawerOpen(false);
    api.logout();
    setSignedIn(false);
  };

  return (
    <div className="min-h-dvh flex bg-[var(--pc-bg)] text-[var(--pc-text)]">
      {/* Desktop sidebar */}
      <aside className="hidden md:flex md:w-60 md:flex-col md:sticky md:top-0 md:h-dvh border-r border-[var(--pc-border)] bg-[var(--pc-surface)] shrink-0">
        <div className="p-4 border-b border-[var(--pc-border)] flex items-center justify-between">
          {renderBrandButton()}
        </div>
        <div className="flex-1 overflow-y-auto p-3">{renderNav()}</div>
        <div className="p-3 border-t border-[var(--pc-border)] space-y-1">
          {workspace?.support_url && (
            <a
              href={workspace.support_url}
              target="_blank"
              rel="noreferrer"
              className="pc-btn pc-btn--ghost pc-btn--sm w-full justify-start no-underline"
            >
              <LifeBuoy size={15} aria-hidden="true" /> Help &amp; Bug Reports
            </a>
          )}
          <Button
            variant="ghost"
            size="sm"
            className="w-full justify-start"
            onClick={() => setBackupsOpen(true)}
          >
            <HardDriveDownload size={15} aria-hidden="true" /> Backups
          </Button>
          <Button
            variant="ghost"
            size="sm"
            className="w-full justify-start"
            aria-label={themeLabel}
            title={themeLabel}
            onClick={toggleScheme}
          >
            {scheme === "dark" ? (
              <Sun size={15} aria-hidden="true" />
            ) : (
              <Moon size={15} aria-hidden="true" />
            )}
            {scheme === "dark" ? "Light theme" : "Dark theme"}
          </Button>
          <Button
            variant="ghost"
            size="sm"
            className="w-full justify-start"
            onClick={handleSignOut}
          >
            <LogOut size={15} aria-hidden="true" /> Sign out
          </Button>
        </div>
      </aside>

      {/* Mobile slide-over navigation drawer */}
      {drawerOpen && (
        <div
          className="md:hidden fixed inset-0 z-50 flex"
          data-pc-scroll-lock="true"
          role="dialog"
          aria-modal="true"
          aria-label="Navigation menu"
        >
          <div
            className="fixed inset-0 bg-black/50 backdrop-blur-[2px]"
            data-testid="mobile-nav-backdrop"
            onClick={() => setDrawerOpen(false)}
          />
          <aside className="relative z-10 w-72 max-w-[85vw] h-full bg-[var(--pc-surface)] border-r border-[var(--pc-border)] flex flex-col shadow-2xl">
            <div className="p-4 border-b border-[var(--pc-border)] flex items-center justify-between gap-2">
              {renderBrandButton()}
              <button
                ref={drawerCloseRef}
                type="button"
                className="pc-btn pc-btn--ghost pc-btn--icon"
                aria-label="Close navigation"
                onClick={() => setDrawerOpen(false)}
              >
                <X size={16} aria-hidden="true" />
              </button>
            </div>
            <div className="flex-1 overflow-y-auto p-3">{renderNav()}</div>
            <div className="p-3 border-t border-[var(--pc-border)] space-y-1.5">
              {workspace?.support_url && (
                <a
                  href={workspace.support_url}
                  target="_blank"
                  rel="noreferrer"
                  onClick={() => setDrawerOpen(false)}
                  className="pc-btn pc-btn--ghost pc-btn--sm w-full justify-start no-underline"
                >
                  <LifeBuoy size={15} aria-hidden="true" /> Help &amp; Bug Reports
                </a>
              )}
              <Button
                variant="ghost"
                size="sm"
                className="w-full justify-start"
                onClick={() => {
                  setDrawerOpen(false);
                  setBackupsOpen(true);
                }}
              >
                <HardDriveDownload size={15} aria-hidden="true" /> Backups
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="w-full justify-start"
                aria-label={themeLabel}
                title={themeLabel}
                onClick={toggleScheme}
              >
                {scheme === "dark" ? (
                  <Sun size={15} aria-hidden="true" />
                ) : (
                  <Moon size={15} aria-hidden="true" />
                )}
                {scheme === "dark" ? "Light theme" : "Dark theme"}
              </Button>
              {accountEmail && (
                <div className="px-2.5 pt-1 text-xs text-[var(--pc-text-muted)] break-all">
                  {accountEmail}
                </div>
              )}
              <Button
                variant="secondary"
                size="sm"
                className="w-full"
                onClick={handleSignOut}
              >
                <LogOut size={14} aria-hidden="true" />
                Sign out
              </Button>
            </div>
          </aside>
        </div>
      )}

      {/* Main area */}
      <div className="flex-1 min-w-0 flex flex-col">
        {/* Mobile sticky top bar */}
        <header className="sites-mobile-topbar md:hidden">
          <div className="flex items-center gap-2 min-w-0">
            <span className="relative inline-flex">
              <Button
                variant="ghost"
                size="icon"
                aria-label="Open navigation"
                aria-expanded={drawerOpen}
                onClick={() => setDrawerOpen(true)}
              >
                <Menu size={18} aria-hidden="true" />
              </Button>
              {unreadSubmissions > 0 && (
                <span className="sites-menu-badge" aria-hidden="true">
                  {unreadSubmissions > 99 ? "99+" : unreadSubmissions}
                </span>
              )}
            </span>
            {renderBrandButton()}
          </div>
          <div className="flex items-center gap-1 shrink-0">
            <Button
              variant="ghost"
              size="icon"
              aria-label={themeLabel}
              title={themeLabel}
              onClick={toggleScheme}
            >
              {scheme === "dark" ? (
                <Sun size={15} aria-hidden="true" />
              ) : (
                <Moon size={15} aria-hidden="true" />
              )}
            </Button>
          </div>
        </header>

        <main className="flex-1 p-4 sm:p-6 lg:p-8 max-w-6xl w-full mx-auto">
          {route === "overview" && (
            <OverviewView
              workspace={workspace}
              connection={connection}
              onRefreshWorkspace={loadWorkspace}
              onOpenSiteTab={() => navigate("site")}
            />
          )}
          {route === "inbox" && (
            <InboxView
              onUnreadChange={loadWorkspace}
              onOpenNotifications={() => {
                setConnectTab("notifications");
                navigate("connect");
              }}
            />
          )}
          {route === "site" && (
            <SiteView workspace={workspace} onRefreshWorkspace={loadWorkspace} />
          )}
          {route === "connect" && (
            <ConnectView
              workspace={workspace}
              connection={connection}
              activeTab={connectTab}
              onTabChange={setConnectTab}
              onRetryConnection={() => void checkConnection()}
              onRefreshWorkspace={loadWorkspace}
            />
          )}
        </main>
      </div>

      <BackupsDialog open={backupsOpen} onOpenChange={setBackupsOpen} />
      <AppToastRegion />
    </div>
  );
}
