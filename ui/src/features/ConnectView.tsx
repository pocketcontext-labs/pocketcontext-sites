import { useCallback, useEffect, useState } from "react";
import {
  Check,
  Copy,
  ExternalLink,
  Globe,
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
    <div className="flex flex-col sm:flex-row sm:items-center gap-2 rounded-lg border border-[var(--pc-border-strong)] bg-[var(--pc-surface-subtle)] px-3 py-2">
      <code className="flex-1 min-w-0 break-all text-xs sm:text-sm font-mono text-[var(--pc-text)]">
        {value}
      </code>
      <Button
        variant="secondary"
        size="sm"
        className="self-start sm:self-auto"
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

  const exceptions = workspace?.settings.mcp_redirect_exceptions || [];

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

  const cursorEnabled = exceptions.includes(CURSOR_CALLBACK_URI);

  return (
    <div className="space-y-6 max-w-4xl">
      {/* MCP Connection */}
      <section className="pc-card p-5 space-y-4">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Plug size={16} className="text-[var(--pc-accent)]" />
            <h2 className="text-base font-semibold">Connect via MCP (OAuth 2.1)</h2>
          </div>
          {connection.kind === "unknown" && (
            <Button variant="ghost" size="sm" onClick={onRetryConnection}>
              <RefreshCw size={13} /> Retry
            </Button>
          )}
        </div>

        {connection.kind === "mcp" ? (
          <div className="space-y-2">
            <p className="text-xs text-[var(--pc-text-muted)]">
              Add this HTTPS MCP server URL in Claude, ChatGPT, Antigravity, or Cursor. Authenticate with 1-click sign-in—no API keys needed.
            </p>
            <CopyBox value={connection.url} label="MCP URL" />
          </div>
        ) : connection.kind === "local" ? (
          <div className="space-y-2">
            <p className="text-xs text-[var(--pc-text-muted)]">
              Running in local loopback mode. Install the embedded agent skill or start with{" "}
              <code className="font-mono">--headless --domain HOST --mcp</code> for remote MCP OAuth 2.1.
            </p>
            <CopyBox value={SKILL_COMMAND} label="Skill install command" />
          </div>
        ) : (
          <div className="text-xs text-[var(--pc-text-muted)]">Checking MCP endpoint...</div>
        )}

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 pt-2">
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
      </section>

      {/* Dual-MCP Publishing & Custom Domain Workflow */}
      <section className="pc-card p-5 space-y-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Globe size={16} className="text-[var(--pc-accent)]" />
            <h2 className="text-base font-semibold">Custom Domain &amp; Agent Workflow</h2>
          </div>
          {workspace?.manage_url && (
            <a
              href={workspace.manage_url}
              target="_blank"
              rel="noreferrer"
              className="pc-btn pc-btn--secondary pc-btn--sm"
            >
              Manage domain on Drop <ExternalLink size={13} />
            </a>
          )}
        </div>
        <p className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
          For domain security and accountability, PocketContext Sites serves public websites{" "}
          <strong>exclusively on your custom domain</strong>—never on{" "}
          <code className="font-mono">{workspace?.drop_domain || window.location.host}</code>,
          which stays strictly private for the PocketContext Sites app and MCP. Connect your agent
          to both{" "}
          <strong>Sites MCP</strong> and <strong>Drop MCP</strong> to automate the full flow:
        </p>
        <ol className="list-decimal pl-5 text-xs text-[var(--pc-text-muted)] space-y-1">
          <li>Build and preview your website locally on your machine until you approve it.</li>
          <li>Publish the release to this workspace via <strong>Sites MCP</strong> (<code className="font-mono">sites_write</code>).</li>
          <li>Attach your custom domain via <strong>Drop MCP</strong> (<code className="font-mono">custom_domain.set</code>; requires positive Drop credits) and add the returned DNS records.</li>
          <li>Verify HTTPS activation (<code className="font-mono">custom_domain.check</code>) and visit your live custom domain.</li>
        </ol>
        <div className="space-y-1.5 pt-1">
          <div className="text-xs font-semibold text-[var(--pc-text)]">
            Starter prompt for an agent with Sites MCP + Drop MCP
          </div>
          <CopyBox value={buildEndToEndAgentPrompt(workspace)} label="Agent workflow prompt" />
        </div>
      </section>

      {/* Connected Apps */}
      {connection.kind === "mcp" && (
        <section className="pc-card p-5 space-y-4">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <ShieldCheck size={16} className="text-[var(--pc-accent)]" />
              <h2 className="text-base font-semibold">Connected Apps & Native Redirects</h2>
            </div>
            <Button variant="ghost" size="sm" onClick={() => void loadApps()}>
              <RefreshCw size={13} /> Refresh
            </Button>
          </div>

          {appsLoading ? (
            <div className="text-xs text-[var(--pc-text-muted)]">Loading connected apps...</div>
          ) : !apps || apps.length === 0 ? (
            <div className="text-xs text-[var(--pc-text-muted)]">No connected MCP apps yet.</div>
          ) : (
            <div className="divide-y divide-[var(--pc-border)] rounded-lg border border-[var(--pc-border)]">
              {apps.map((app) => (
                <div
                  key={app.id}
                  className="px-3.5 py-2.5 flex items-center justify-between gap-2 text-xs"
                >
                  <div>
                    <div className="font-semibold">{app.name}</div>
                    <div className="text-[11px] text-[var(--pc-text-muted)] font-mono">
                      Connected {new Date(app.created * 1000).toLocaleString()}
                    </div>
                  </div>
                  <Button
                    variant="danger"
                    size="sm"
                    onClick={async () => {
                      await api.revokeConnectedApp(app.id);
                      await loadApps();
                      toast({ title: `Disconnected ${app.name}` });
                    }}
                  >
                    Revoke
                  </Button>
                </div>
              ))}
            </div>
          )}

          <div className="pt-2 border-t border-[var(--pc-border)] space-y-3">
            <div className="flex items-center justify-between gap-3">
              <div>
                <div className="text-xs font-semibold">Allow Cursor native OAuth callback</div>
                <div className="text-[11px] font-mono text-[var(--pc-text-muted)]">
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
                className="pc-input text-xs font-mono flex-1"
              />
              <Button type="submit" variant="secondary" size="sm" disabled={saving}>
                <Plus size={14} /> Add URI
              </Button>
            </form>

            {exceptions.filter((u) => u !== CURSOR_CALLBACK_URI).length > 0 && (
              <div className="space-y-1">
                {exceptions
                  .filter((u) => u !== CURSOR_CALLBACK_URI)
                  .map((uri) => (
                    <div
                      key={uri}
                      className="flex items-center justify-between text-xs font-mono bg-[var(--pc-surface-subtle)] rounded px-2.5 py-1.5"
                    >
                      <span className="truncate">{uri}</span>
                      <Button
                        variant="ghost"
                        size="icon"
                        onClick={() => void saveExceptions(exceptions.filter((u) => u !== uri))}
                      >
                        <Trash2 size={13} />
                      </Button>
                    </div>
                  ))}
              </div>
            )}
          </div>
        </section>
      )}

      {/* Site Settings */}
      {workspace && (
        <section className="pc-card p-5 space-y-4">
          <div className="flex items-center gap-2">
            <Settings size={16} className="text-[var(--pc-accent)]" />
            <h2 className="text-base font-semibold">Site & Analytics Settings</h2>
          </div>

          <div className="space-y-3">
            <div className="flex items-center justify-between gap-3">
              <div>
                <div className="text-sm font-medium">First-party analytics</div>
                <div className="text-xs text-[var(--pc-text-muted)]">
                  Collect privacy-first pageviews, referrers, countries, and custom events on <code className="font-mono">/_s/e</code>.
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
              <div>
                <div className="text-sm font-medium">Auto-inject analytics script</div>
                <div className="text-xs text-[var(--pc-text-muted)]">
                  Automatically inject <code className="font-mono">&lt;script defer src="/_s/m.js"&gt;</code> into served HTML pages.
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
              <div>
                <div className="text-sm font-medium">Clean URLs</div>
                <div className="text-xs text-[var(--pc-text-muted)]">
                  Resolve <code className="font-mono">/about</code> to <code className="font-mono">/about.html</code> or <code className="font-mono">/about/index.html</code>.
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

          <form
            onSubmit={(e) => void handleSaveResend(e)}
            className="pt-4 border-t border-[var(--pc-border)] space-y-2.5"
          >
            <div className="flex items-center justify-between">
              <div className="text-xs font-semibold">Optional Resend API Key (Form Email Alerts)</div>
              {workspace.settings.resend_configured && (
                <span className="rounded bg-emerald-500/12 px-2 py-0.5 text-[10px] font-semibold text-emerald-700 dark:text-emerald-300">
                  Configured
                </span>
              )}
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              <input
                type="password"
                value={resendKey}
                onChange={(e) => setResendKey(e.target.value)}
                placeholder="re_... (write-only, never exposed to MCP)"
                className="pc-input text-xs font-mono"
              />
              <input
                type="email"
                value={resendFrom}
                onChange={(e) => setResendFrom(e.target.value)}
                placeholder="From email (e.g. alerts@yourdomain.com)"
                className="pc-input text-xs"
              />
            </div>
            <Button type="submit" variant="secondary" size="sm">
              Save Resend settings
            </Button>
          </form>
        </section>
      )}

      {/* Embedded Skill */}
      <section className="pc-card p-5 space-y-2">
        <div className="flex items-center gap-2 text-sm font-semibold">
          <Terminal size={15} /> Local CLI & Agent Skill
        </div>
        <p className="text-xs text-[var(--pc-text-muted)]">
          Install the PocketContext Sites skill for local agents using:
        </p>
        <CopyBox value={SKILL_COMMAND} label="CLI command" />
      </section>
    </div>
  );
}
