import { useCallback, useEffect, useState } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  Eye,
  EyeOff,
  Globe,
  LifeBuoy,
  Plug,
  Plus,
  RefreshCw,
  Settings,
  ShieldCheck,
  Terminal,
  Trash2,
} from "lucide-react";
import { api, type ConnectedApp, type ConnectionState } from "../api";
import { message } from "../errors";
import { Button, Switch, toast } from "../components/ui/primitives";
import { WakeWatcherCard, type WakeScopeOption } from "../components/WakeWatcherCard";
import { buildEndToEndAgentPrompt, type WorkspaceInfo } from "../sites/types";

const CURSOR_CALLBACK_URI = "cursor://anysphere.cursor-mcp/oauth/callback";
const SKILL_COMMAND = "./pocketcontext-sites skill";

const MCP_TOOLS = [
  {
    name: "sites_read",
    desc: "Inspect workspace info, releases, files, Media Library, redirects, live analytics, forms, and contact submissions.",
  },
  {
    name: "sites_write",
    desc: "Publish atomic multi-file releases, patch single files, create ZIP/blob upload links, roll back releases, and triage inbox messages.",
  },
  {
    name: "sites_query",
    desc: "Run bounded read-only SQL SELECT queries over analytics_events, site_submissions, site_files, and releases.",
  },
  {
    name: "sites_search",
    desc: "Full-text search across published HTML/text files, contact submissions, and Media Library metadata.",
  },
  {
    name: "sites_schema",
    desc: "Discover allowlisted SQL tables, columns, limits, and search indexes.",
  },
];

function CopyBox({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      toast({ title: `${label} copied` });
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      toast({ title: `Could not copy ${label.toLowerCase()}` });
    }
  };

  return (
    <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--pc-border-strong)] bg-[var(--pc-surface-subtle)] px-3 py-2">
      <code className="flex-1 min-w-0 break-all text-xs sm:text-sm font-mono text-[var(--pc-text)]">
        {value}
      </code>
      <Button
        variant="secondary"
        size="sm"
        className="shrink-0"
        onClick={() => void handleCopy()}
      >
        {copied ? <Check size={14} /> : <Copy size={14} />}
        {copied ? "Copied" : "Copy"}
      </Button>
    </div>
  );
}

export function ConnectView({
  workspace,
  connection,
  onRetryConnection,
  onRefreshWorkspace,
}: {
  workspace: WorkspaceInfo | null;
  connection: ConnectionState;
  onRetryConnection: () => void;
  onRefreshWorkspace: () => Promise<void>;
}) {
  const [apps, setApps] = useState<ConnectedApp[] | null>(null);
  const [appsLoading, setAppsLoading] = useState(true);
  const [newURI, setNewURI] = useState("");
  const [saving, setSaving] = useState(false);
  const [resendKey, setResendKey] = useState("");
  const [resendFrom, setResendFrom] = useState(workspace?.settings.resend_from_email || "");
  const [formScopes, setFormScopes] = useState<WakeScopeOption[]>([]);
  const [workflowCopied, setWorkflowCopied] = useState(false);
  const [showWorkflowPrompt, setShowWorkflowPrompt] = useState(false);

  const exceptions = workspace?.settings.mcp_redirect_exceptions || [];

  useEffect(() => {
    let active = true;
    api
      .readForms()
      .then((res) => {
        if (!active) return;
        setFormScopes(
          (res.items || []).map((f) => ({
            id: f.id,
            label: f.name || `/${f.slug}`,
          })),
        );
      })
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);

  const loadApps = useCallback(async () => {
    setAppsLoading(true);
    try {
      setApps(await api.connectedApps());
    } catch {
      setApps(null);
    } finally {
      setAppsLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadApps();
  }, [loadApps]);

  useEffect(() => {
    setResendFrom(workspace?.settings.resend_from_email || "");
  }, [workspace?.settings.resend_from_email]);

  const saveExceptions = async (next: string[]) => {
    setSaving(true);
    try {
      await api.updateMCPRedirectExceptions(next);
      await onRefreshWorkspace();
      toast({ title: "Redirect exceptions updated" });
    } catch (e) {
      toast({ title: "Update failed", description: message(e) });
    } finally {
      setSaving(false);
    }
  };

  const updateSiteSetting = async (patch: Record<string, unknown>, label: string) => {
    try {
      await api.updateSettings(patch);
      await onRefreshWorkspace();
      toast({ title: label });
    } catch (e) {
      toast({ title: "Setting update failed", description: message(e) });
    }
  };

  const handleSaveResend = async (e: React.FormEvent) => {
    e.preventDefault();
    const patch: Record<string, unknown> = { resend_from_email: resendFrom.trim() };
    if (resendKey.trim()) patch.resend_api_key = resendKey.trim();
    await updateSiteSetting(patch, "Resend email settings saved");
    setResendKey("");
  };

  const handleClearResendKey = async () => {
    await updateSiteSetting({ resend_api_key: "" }, "Resend API key cleared");
    setResendKey("");
  };

  const cursorEnabled = exceptions.includes(CURSOR_CALLBACK_URI);
  const workflowPrompt = buildEndToEndAgentPrompt(workspace);

  const copyWorkflowPrompt = async () => {
    try {
      await navigator.clipboard.writeText(workflowPrompt);
      setWorkflowCopied(true);
      toast({ title: "Starter prompt copied" });
      window.setTimeout(() => setWorkflowCopied(false), 1800);
    } catch {
      toast({ title: "Could not copy prompt" });
    }
  };

  return (
    <div className="space-y-5 max-w-4xl">
      {/* 1. MCP Connection */}
      <section className="pc-card p-4 sm:p-5 space-y-3.5">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <Plug size={16} className="text-[var(--pc-accent)] shrink-0" />
            <h2 className="text-base font-semibold truncate">Connect via MCP</h2>
          </div>
          {connection.kind === "unknown" && (
            <Button variant="ghost" size="sm" onClick={onRetryConnection}>
              <RefreshCw size={13} /> Retry
            </Button>
          )}
        </div>

        {connection.kind === "mcp" ? (
          <div className="space-y-2.5">
            <p className="text-xs text-[var(--pc-text-muted)]">
              Add this HTTPS MCP URL in Grok Bot, Cursor, Claude, ChatGPT, or Antigravity. Sign-in is automatic via OAuth.
            </p>
            <CopyBox value={connection.url} label="MCP URL" />
          </div>
        ) : connection.kind === "local" ? (
          <div className="space-y-2.5">
            <p className="text-xs text-[var(--pc-text-muted)]">
              Running in local loopback mode. Install the embedded agent skill or start with{" "}
              <code className="font-mono">--headless --domain HOST --mcp</code> for remote MCP OAuth 2.1.
            </p>
            <CopyBox value={SKILL_COMMAND} label="Skill install command" />
          </div>
        ) : (
          <div className="text-xs text-[var(--pc-text-muted)]">Checking MCP endpoint…</div>
        )}

        <details className="border-t border-[var(--pc-border)] pt-3">
          <summary className="cursor-pointer text-xs font-medium text-[var(--pc-text-muted)] select-none">
            Available MCP tools ({MCP_TOOLS.length})
          </summary>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 pt-3">
            {MCP_TOOLS.map((tool) => (
              <div
                key={tool.name}
                className="rounded-lg border border-[var(--pc-border)] p-3 bg-[var(--pc-surface-subtle)]/40"
              >
                <div className="font-mono text-xs font-semibold text-[var(--pc-accent)]">
                  {tool.name}
                </div>
                <div className="text-xs text-[var(--pc-text-muted)] mt-1">{tool.desc}</div>
              </div>
            ))}
          </div>
        </details>
      </section>

      {/* 2. Wake agents automatically */}
      <WakeWatcherCard scopes={formScopes} />

      {/* 3. Connected Apps */}
      {connection.kind === "mcp" && (
        <section className="pc-card p-4 sm:p-5 space-y-3.5">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 min-w-0">
              <ShieldCheck size={16} className="text-[var(--pc-accent)] shrink-0" />
              <h2 className="text-base font-semibold truncate">Connected apps</h2>
            </div>
            <Button variant="ghost" size="sm" onClick={() => void loadApps()}>
              <RefreshCw size={13} /> Refresh
            </Button>
          </div>

          {appsLoading ? (
            <div className="text-xs text-[var(--pc-text-muted)]">Loading connected apps…</div>
          ) : !apps || apps.length === 0 ? (
            <div className="text-xs text-[var(--pc-text-muted)]">No connected MCP apps yet.</div>
          ) : (
            <div className="divide-y divide-[var(--pc-border)] rounded-lg border border-[var(--pc-border)]">
              {apps.map((app) => (
                <div
                  key={app.id}
                  className="px-3.5 py-2.5 flex items-center justify-between gap-3 text-xs"
                >
                  <div className="min-w-0">
                    <div className="font-semibold text-[var(--pc-text)] truncate">{app.name}</div>
                    <div className="text-[11px] text-[var(--pc-text-muted)]">
                      Connected {formatShortDate(app.created)}
                    </div>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
                    className="shrink-0"
                    onClick={async () => {
                      await api.revokeConnectedApp(app.id);
                      await loadApps();
                      toast({ title: `Disconnected ${app.name}` });
                    }}
                  >
                    Disconnect
                  </Button>
                </div>
              ))}
            </div>
          )}

          <details
            className="border-t border-[var(--pc-border)] pt-3"
            open={exceptions.length > 0}
          >
            <summary className="cursor-pointer text-xs font-medium text-[var(--pc-text-muted)] select-none">
              Native desktop OAuth callbacks
            </summary>
            <div className="space-y-3 pt-3">
              <div className="flex items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-xs font-semibold">Allow Cursor desktop</div>
                  <div className="text-[11px] font-mono text-[var(--pc-text-muted)] truncate">
                    {CURSOR_CALLBACK_URI}
                  </div>
                </div>
                <Switch
                  checked={cursorEnabled}
                  disabled={saving}
                  aria-label="Allow Cursor OAuth callback"
                  onCheckedChange={(on) => {
                    const next = on
                      ? [...exceptions, CURSOR_CALLBACK_URI]
                      : exceptions.filter((u) => u !== CURSOR_CALLBACK_URI);
                    void saveExceptions(next);
                  }}
                />
              </div>

              <form
                className="flex gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!newURI.trim()) return;
                  void saveExceptions([...exceptions, newURI.trim()]);
                  setNewURI("");
                }}
              >
                <input
                  value={newURI}
                  onChange={(e) => setNewURI(e.target.value)}
                  placeholder="custom-app://oauth/callback"
                  className="pc-input text-base sm:text-xs font-mono flex-1 min-w-0"
                />
                <Button type="submit" variant="secondary" size="sm" disabled={saving} className="shrink-0">
                  <Plus size={14} /> Add
                </Button>
              </form>

              {exceptions.filter((u) => u !== CURSOR_CALLBACK_URI).length > 0 && (
                <div className="space-y-1">
                  {exceptions
                    .filter((u) => u !== CURSOR_CALLBACK_URI)
                    .map((uri) => (
                      <div
                        key={uri}
                        className="flex items-center justify-between gap-2 text-xs font-mono bg-[var(--pc-surface-subtle)] rounded px-2.5 py-1.5"
                      >
                        <span className="truncate min-w-0">{uri}</span>
                        <Button
                          variant="ghost"
                          size="icon"
                          aria-label={`Remove ${uri}`}
                          onClick={() => void saveExceptions(exceptions.filter((u) => u !== uri))}
                        >
                          <Trash2 size={13} />
                        </Button>
                      </div>
                    ))}
                </div>
              )}
            </div>
          </details>
        </section>
      )}

      {/* 4. Custom Domain & Agent Workflow */}
      <section className="pc-card p-4 sm:p-5 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 min-w-0">
            <Globe size={16} className="text-[var(--pc-accent)] shrink-0" />
            <h2 className="text-base font-semibold">Custom domain</h2>
          </div>
          <div className="flex items-center gap-2 flex-wrap">
            {workspace?.support_url && (
              <a
                href={workspace.support_url}
                target="_blank"
                rel="noreferrer"
                className="pc-btn pc-btn--ghost pc-btn--sm"
              >
                <LifeBuoy size={13} /> Help &amp; Report a bug <ExternalLink size={12} />
              </a>
            )}
            {workspace?.manage_url && (
              <a
                href={workspace.manage_url}
                target="_blank"
                rel="noreferrer"
                className="pc-btn pc-btn--secondary pc-btn--sm"
              >
                Manage on Drop <ExternalLink size={13} />
              </a>
            )}
          </div>
        </div>
        <p className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
          Public websites are served exclusively on your custom domain
          {workspace?.custom_domain ? (
            <>
              {" "}
              (<code className="font-mono">{workspace.custom_domain}</code>)
            </>
          ) : null}
          . <code className="font-mono break-all">{workspace?.drop_domain || window.location.host}</code> stays private for Studio and MCP.
        </p>

        <div className="flex flex-wrap items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => void copyWorkflowPrompt()}>
            {workflowCopied ? <Check size={14} /> : <Copy size={14} />}
            {workflowCopied ? "Copied" : "Copy deploy prompt"}
          </Button>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => setShowWorkflowPrompt((v) => !v)}
          >
            {showWorkflowPrompt ? <EyeOff size={14} /> : <Eye size={14} />}
            {showWorkflowPrompt ? "Hide prompt" : "Show prompt"}
          </Button>
        </div>

        {showWorkflowPrompt && (
          <pre className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)] p-3 text-xs font-mono whitespace-pre-wrap break-words text-[var(--pc-text)]">
            {workflowPrompt}
          </pre>
        )}

        <details className="border-t border-[var(--pc-border)] pt-3">
          <summary className="cursor-pointer text-xs font-medium text-[var(--pc-text-muted)] select-none">
            How Sites MCP + Drop MCP publishing works
          </summary>
          <ol className="list-decimal pl-5 pt-2.5 text-xs text-[var(--pc-text-muted)] space-y-1">
            <li>Build and preview your website locally until you approve it.</li>
            <li>Publish the release via <strong>Sites MCP</strong> (<code className="font-mono">sites_write</code>).</li>
            <li>Attach your custom domain via <strong>Drop MCP</strong> (<code className="font-mono">custom_domain.set</code>) and add DNS records.</li>
            <li>Verify HTTPS (<code className="font-mono">custom_domain.check</code>) and open your live site.</li>
          </ol>
        </details>
      </section>

      {/* 5. Site Settings */}
      {workspace && (
        <section className="pc-card p-4 sm:p-5 space-y-4">
          <div className="flex items-center gap-2">
            <Settings size={16} className="text-[var(--pc-accent)] shrink-0" />
            <h2 className="text-base font-semibold">Site &amp; analytics settings</h2>
          </div>

          <div className="space-y-3">
            <div className="flex items-center justify-between gap-3">
              <div className="min-w-0">
                <div className="text-sm font-medium">First-party analytics</div>
                <div className="text-xs text-[var(--pc-text-muted)]">
                  Privacy-first pageviews, referrers, and events on <code className="font-mono">/_s/e</code>.
                </div>
              </div>
              <Switch
                checked={workspace.settings.analytics_enabled}
                aria-label="Enable analytics"
                onCheckedChange={(v) =>
                  void updateSiteSetting({ analytics_enabled: v }, "Analytics setting saved")
                }
              />
            </div>

            <div className="flex items-center justify-between gap-3">
              <div className="min-w-0">
                <div className="text-sm font-medium">Auto-inject analytics script</div>
                <div className="text-xs text-[var(--pc-text-muted)]">
                  Add <code className="font-mono">/_s/m.js</code> automatically to served HTML pages.
                </div>
              </div>
              <Switch
                checked={workspace.settings.analytics_inject_script}
                aria-label="Auto-inject analytics script"
                onCheckedChange={(v) =>
                  void updateSiteSetting({ analytics_inject_script: v }, "Auto-inject updated")
                }
              />
            </div>

            <div className="flex items-center justify-between gap-3">
              <div className="min-w-0">
                <div className="text-sm font-medium">Clean URLs</div>
                <div className="text-xs text-[var(--pc-text-muted)]">
                  Resolve <code className="font-mono">/about</code> to <code className="font-mono">/about.html</code>.
                </div>
              </div>
              <Switch
                checked={workspace.settings.clean_urls}
                aria-label="Enable clean URLs"
                onCheckedChange={(v) =>
                  void updateSiteSetting({ clean_urls: v }, "Clean URLs updated")
                }
              />
            </div>
          </div>

          <details
            className="border-t border-[var(--pc-border)] pt-3"
            open={Boolean(workspace.settings.resend_configured)}
          >
            <summary className="cursor-pointer text-xs font-medium text-[var(--pc-text-muted)] select-none">
              Email alerts via Resend (optional)
              {workspace.settings.resend_configured ? " · Configured" : ""}
            </summary>
            <form
              onSubmit={(e) => void handleSaveResend(e)}
              className="pt-3 space-y-2.5"
            >
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="password"
                  value={resendKey}
                  onChange={(e) => setResendKey(e.target.value)}
                  placeholder={workspace.settings.resend_configured ? "Saved (••••••••)" : "re_... API key"}
                  className="pc-input text-base sm:text-xs font-mono"
                />
                <input
                  type="email"
                  value={resendFrom}
                  onChange={(e) => setResendFrom(e.target.value)}
                  placeholder="alerts@yourdomain.com"
                  className="pc-input text-base sm:text-xs"
                />
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Button type="submit" variant="secondary" size="sm">
                  Save Resend settings
                </Button>
                {workspace.settings.resend_configured && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => void handleClearResendKey()}
                  >
                    Clear API key
                  </Button>
                )}
              </div>
            </form>
          </details>
        </section>
      )}

      {/* 6. Embedded Skill */}
      <details className="pc-card p-4 sm:p-5">
        <summary className="cursor-pointer flex items-center gap-2 text-sm font-semibold select-none">
          <Terminal size={15} className="text-[var(--pc-accent)] shrink-0" />
          Local CLI &amp; Agent Skill
        </summary>
        <div className="pt-3 space-y-2">
          <p className="text-xs text-[var(--pc-text-muted)]">
            Install the PocketContext Sites skill for local agents:
          </p>
          <CopyBox value={SKILL_COMMAND} label="CLI command" />
        </div>
      </details>
    </div>
  );
}

function formatShortDate(unixSeconds: number): string {
  if (!unixSeconds) return "";
  return new Date(unixSeconds * 1000).toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}
