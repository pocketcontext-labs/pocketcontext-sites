import { useCallback, useEffect, useState } from "react";
import {
  Bell,
  BellRing,
  Check,
  Copy,
  ExternalLink,
  Eye,
  EyeOff,
  Globe,
  Mail,
  Plug,
  Plus,
  RefreshCw,
  Send,
  Settings,
  ShieldCheck,
  Terminal,
  Trash2,
} from "lucide-react";
import { api, type ConnectedApp, type ConnectionState } from "../api";
import { message } from "../errors";
import { Button, Switch, toast } from "../components/ui/primitives";
import { WakeWatcherCard, type WakeScopeOption } from "../components/WakeWatcherCard";
import { buildEndToEndAgentPrompt, type SiteForm, type WorkspaceInfo } from "../sites/types";

export type ConnectTab = "general" | "notifications" | "webhooks" | "mcp";

const CURSOR_CALLBACK_URI = "cursor://anysphere.cursor-mcp/oauth/callback";
const SKILL_COMMAND = "./pocketcontext-sites skill";

const MCP_TOOLS = [
  {
    name: "sites_read",
    desc: "Inspect workspace info, releases, files, Media Library, redirects, live analytics, forms, submissions, and wake webhook status.",
  },
  {
    name: "sites_write",
    desc: "Publish atomic releases, patch files, manage redirects/forms/media, configure and test Resend, form alerts, and wake webhooks.",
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

const CONNECT_TABS: { id: ConnectTab; label: string; icon: typeof Settings }[] = [
  { id: "general", label: "General", icon: Settings },
  { id: "notifications", label: "Notifications", icon: Bell },
  { id: "webhooks", label: "Webhooks", icon: BellRing },
  { id: "mcp", label: "MCP", icon: Plug },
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
  activeTab,
  onTabChange,
  onRetryConnection,
  onRefreshWorkspace,
}: {
  workspace: WorkspaceInfo | null;
  connection: ConnectionState;
  activeTab: ConnectTab;
  onTabChange: (tab: ConnectTab) => void;
  onRetryConnection: () => void;
  onRefreshWorkspace: () => Promise<void>;
}) {
  const [apps, setApps] = useState<ConnectedApp[] | null>(null);
  const [appsLoading, setAppsLoading] = useState(true);
  const [newURI, setNewURI] = useState("");
  const [saving, setSaving] = useState(false);

  // Resend state
  const [resendKey, setResendKey] = useState("");
  const [resendFrom, setResendFrom] = useState(workspace?.settings.resend_from_email || "");

  // Forms & per-form alerts state
  const [forms, setForms] = useState<SiteForm[]>(workspace?.forms || []);
  const [editFormSlug, setEditFormSlug] = useState("contact");
  const [webhookUrl, setWebhookUrl] = useState("");
  const [webhookSecret, setWebhookSecret] = useState("");
  const [webhookFormat, setWebhookFormat] = useState("auto");
  const [notifyEmail, setNotifyEmail] = useState("");
  const [savingForm, setSavingForm] = useState(false);
  const [testingForm, setTestingForm] = useState(false);

  // Deploy prompt state
  const [workflowCopied, setWorkflowCopied] = useState(false);
  const [showWorkflowPrompt, setShowWorkflowPrompt] = useState(false);

  const exceptions = workspace?.settings.mcp_redirect_exceptions || [];

  const loadForms = useCallback(async () => {
    try {
      const res = await api.readForms();
      const next = res.items || [];
      setForms(next);
      setEditFormSlug((prev) => {
        if (prev && next.some((f) => f.slug === prev)) return prev;
        return next[0]?.slug || "contact";
      });
    } catch {
      // Keep existing workspace forms if refresh fails
    }
  }, []);

  useEffect(() => {
    void loadForms();
  }, [loadForms]);

  const activeEditForm = forms.find((f) => f.slug === editFormSlug) || forms[0] || null;

  useEffect(() => {
    setNotifyEmail(activeEditForm?.notify_email_to || "");
    setWebhookFormat(activeEditForm?.notify_webhook_format || "auto");
    setWebhookUrl("");
    setWebhookSecret("");
  }, [editFormSlug, activeEditForm?.notify_email_to, activeEditForm?.notify_webhook_format]);

  const formScopes: WakeScopeOption[] = forms.map((f) => ({
    id: f.id,
    label: f.name || `/${f.slug}`,
  }));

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

  const handleSaveAlerts = async (e: React.FormEvent) => {
    e.preventDefault();
    setSavingForm(true);
    try {
      const patch: Record<string, unknown> = {
        slug: editFormSlug,
        notify_email_to: notifyEmail.trim(),
        notify_webhook_format: webhookFormat,
      };
      if (webhookUrl.trim()) {
        patch.notify_webhook_url = webhookUrl.trim();
      }
      if (webhookSecret.trim()) {
        patch.notify_webhook_secret = webhookSecret.trim();
      }
      await api.updateForm(patch);
      setWebhookUrl("");
      setWebhookSecret("");
      await Promise.all([loadForms(), onRefreshWorkspace()]);
      toast({ title: "Form alerts saved" });
    } catch (err) {
      toast({ title: "Could not save alerts", description: message(err) });
    } finally {
      setSavingForm(false);
    }
  };

  const handleClearWebhook = async () => {
    setSavingForm(true);
    try {
      await api.updateForm({ slug: editFormSlug, notify_webhook_url: "", notify_webhook_secret: "" });
      setWebhookUrl("");
      setWebhookSecret("");
      await Promise.all([loadForms(), onRefreshWorkspace()]);
      toast({ title: "Webhook cleared" });
    } catch (err) {
      toast({ title: "Could not clear webhook", description: message(err) });
    } finally {
      setSavingForm(false);
    }
  };

  const handleClearWebhookSecret = async () => {
    setSavingForm(true);
    try {
      await api.updateForm({ slug: editFormSlug, notify_webhook_secret: "" });
      setWebhookSecret("");
      await Promise.all([loadForms(), onRefreshWorkspace()]);
      toast({ title: "Webhook signing secret cleared" });
    } catch (err) {
      toast({ title: "Could not clear signing secret", description: message(err) });
    } finally {
      setSavingForm(false);
    }
  };

  const handleTestAlert = async () => {
    setTestingForm(true);
    try {
      const res = await api.testFormAlert(editFormSlug);
      await Promise.all([loadForms(), onRefreshWorkspace()]);
      toast({ title: `Test alert sent (${res.sent.join(", ")})` });
    } catch (err) {
      await Promise.all([loadForms(), onRefreshWorkspace()]);
      toast({ title: "Test alert failed", description: message(err) });
    } finally {
      setTestingForm(false);
    }
  };

  const cursorEnabled = exceptions.includes(CURSOR_CALLBACK_URI);
  const workflowPrompt = buildEndToEndAgentPrompt(workspace);

  const copyWorkflowPrompt = async () => {
    try {
      await navigator.clipboard.writeText(workflowPrompt);
      setWorkflowCopied(true);
      toast({ title: "Deploy prompt copied" });
      window.setTimeout(() => setWorkflowCopied(false), 1800);
    } catch {
      toast({ title: "Could not copy prompt" });
    }
  };

  return (
    <div className="space-y-5 max-w-4xl">
      {/* Category Tabs */}
      <div
        role="tablist"
        aria-label="Connect and settings categories"
        className="flex flex-wrap items-center gap-1.5 border-b border-[var(--pc-border)] pb-3"
      >
        {CONNECT_TABS.map((t) => {
          const Icon = t.icon;
          const active = activeTab === t.id;
          return (
            <button
              key={t.id}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => onTabChange(t.id)}
              className={`inline-flex items-center gap-2 rounded-lg px-3.5 py-2 text-xs sm:text-sm font-medium border transition cursor-pointer ${
                active
                  ? "border-[var(--pc-accent)] bg-[var(--pc-accent)]/12 text-[var(--pc-accent)]"
                  : "border-transparent text-[var(--pc-text-muted)] hover:bg-[var(--pc-surface-subtle)] hover:text-[var(--pc-text)]"
              }`}
            >
              <Icon size={15} />
              {t.label}
            </button>
          );
        })}
      </div>

      {/* TAB 1: GENERAL */}
      {activeTab === "general" && (
        <div className="space-y-5">
          <section className="pc-card p-4 sm:p-5 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <Globe size={16} className="text-[var(--pc-accent)] shrink-0" />
                <h2 className="text-base font-semibold">Custom domain</h2>
              </div>
              {workspace?.manage_url && (
                <a
                  href={workspace.manage_url}
                  target="_blank"
                  rel="noreferrer"
                  className="pc-btn pc-btn--secondary pc-btn--sm no-underline"
                >
                  Manage on Drop <ExternalLink size={12} />
                </a>
              )}
            </div>
            <p className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
              Public websites are served exclusively on your custom domain
              {workspace?.custom_domain ? (
                <>
                  {" "}
                  (<code className="font-mono">{workspace.custom_domain}</code>)
                </>
              ) : null}
              . <code className="font-mono break-all">{workspace?.drop_domain || window.location.host}</code> stays private for the Sites app and MCP.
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
          </section>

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
            </section>
          )}
        </div>
      )}

      {/* TAB 2: NOTIFICATIONS (Resend + Per-Form Email & Chat Alerts together) */}
      {activeTab === "notifications" && (
        <div className="space-y-5">
          {workspace && (
            <section className="pc-card p-4 sm:p-5 space-y-3.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <Mail size={16} className="text-[var(--pc-accent)] shrink-0" />
                  <h2 className="text-base font-semibold">Email provider (Resend)</h2>
                </div>
                <span
                  className={
                    workspace.settings.resend_configured
                      ? "rounded-full bg-[var(--pc-accent-soft)] px-2.5 py-0.5 text-[11px] font-semibold text-[var(--pc-accent)]"
                      : "rounded-full bg-[var(--pc-surface-subtle)] px-2.5 py-0.5 text-[11px] font-medium text-[var(--pc-text-muted)]"
                  }
                >
                  {workspace.settings.resend_configured ? "Configured" : "Not configured"}
                </span>
              </div>
              <p className="text-xs text-[var(--pc-text-muted)]">
                Send instant email notifications when visitors submit a form. Write-only API key — never returned in reads, SQL, or backups. Also configurable via API and MCP.
              </p>
              <form onSubmit={(e) => void handleSaveResend(e)} className="space-y-3">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                  <label className="block space-y-1 text-xs font-medium text-[var(--pc-text-muted)]">
                    <span>Resend API key</span>
                    <input
                      type="password"
                      value={resendKey}
                      onChange={(e) => setResendKey(e.target.value)}
                      placeholder={workspace.settings.resend_configured ? "Saved (••••••••)" : "re_... API key"}
                      autoComplete="new-password"
                      className="pc-input w-full text-base sm:text-xs font-mono text-[var(--pc-text)]"
                    />
                  </label>
                  <label className="block space-y-1 text-xs font-medium text-[var(--pc-text-muted)]">
                    <span>From email address</span>
                    <input
                      type="email"
                      value={resendFrom}
                      onChange={(e) => setResendFrom(e.target.value)}
                      placeholder="alerts@yourdomain.com"
                      className="pc-input w-full text-base sm:text-xs text-[var(--pc-text)]"
                    />
                  </label>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button type="submit" variant="primary" size="sm">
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
            </section>
          )}

          <section className="pc-card p-4 sm:p-5 space-y-3.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <Bell size={16} className="text-[var(--pc-accent)] shrink-0" />
                <h2 className="text-base font-semibold">Form alerts (Email &amp; Chat Webhook)</h2>
              </div>
              {forms.length > 0 && (
                <select
                  value={editFormSlug}
                  onChange={(e) => setEditFormSlug(e.target.value)}
                  aria-label="Select form"
                  className="rounded-lg border border-[var(--pc-border-strong)] bg-[var(--pc-surface)] px-2.5 py-1.5 text-xs font-mono text-[var(--pc-text)]"
                >
                  {forms.map((f) => (
                    <option key={f.id} value={f.slug}>
                      /{f.slug} — {f.name}
                    </option>
                  ))}
                </select>
              )}
            </div>

            <p className="text-xs text-[var(--pc-text-muted)]">
              Choose where new submissions to <code className="font-mono">POST /_s/forms/{editFormSlug}</code> are sent. Supports email (via Resend above) and PocketContext Flow, Slack, Discord, Telegram, ntfy, or generic webhooks (signed with <code className="font-mono">X-PocketContext-Signature: sha256=…</code> when a secret is set).
            </p>

            <form onSubmit={(e) => void handleSaveAlerts(e)} className="space-y-3">
              <label className="block space-y-1 text-xs font-medium text-[var(--pc-text-muted)]">
                <span>Alert email recipient</span>
                <input
                  type="email"
                  value={notifyEmail}
                  onChange={(e) => setNotifyEmail(e.target.value)}
                  placeholder="you@yourdomain.com"
                  className="pc-input w-full text-base sm:text-xs text-[var(--pc-text)]"
                />
              </label>

              {notifyEmail.trim() && workspace && !workspace.settings.resend_configured && (
                <p className="text-xs text-amber-600 dark:text-amber-400">
                  Add a Resend API key above to activate email delivery.
                </p>
              )}

              <div className="grid grid-cols-1 sm:grid-cols-[1fr_140px] gap-2.5">
                <label className="block space-y-1 text-xs font-medium text-[var(--pc-text-muted)]">
                  <span>Notification webhook URL (optional, write-only)</span>
                  <input
                    type="url"
                    value={webhookUrl}
                    onChange={(e) => setWebhookUrl(e.target.value)}
                    placeholder={
                      activeEditForm?.webhook_configured
                        ? "Saved (••••••••) — enter new URL to replace"
                        : "https://your-flow.pocketcontext.store/hooks/lead or Slack/Discord URL"
                    }
                    className="pc-input w-full text-base sm:text-xs font-mono text-[var(--pc-text)]"
                  />
                </label>
                <label className="block space-y-1 text-xs font-medium text-[var(--pc-text-muted)]">
                  <span>Format</span>
                  <select
                    value={webhookFormat}
                    onChange={(e) => setWebhookFormat(e.target.value)}
                    aria-label="Webhook format"
                    className="pc-select w-full text-base sm:text-xs font-mono text-[var(--pc-text)]"
                  >
                    <option value="auto">auto</option>
                    <option value="generic">generic</option>
                    <option value="slack">slack</option>
                    <option value="discord">discord</option>
                    <option value="telegram">telegram</option>
                    <option value="ntfy">ntfy</option>
                  </select>
                </label>
              </div>

              <label className="block space-y-1 text-xs font-medium text-[var(--pc-text-muted)]">
                <span>Webhook signing secret (optional, write-only HMAC-SHA256)</span>
                <input
                  type="password"
                  value={webhookSecret}
                  onChange={(e) => setWebhookSecret(e.target.value)}
                  autoComplete="new-password"
                  placeholder={
                    activeEditForm?.webhook_secret_configured
                      ? "Saved (••••••••) — enter new secret to replace"
                      : "whsec_… (for PocketContext Flow X-PocketContext-Signature)"
                  }
                  className="pc-input w-full text-base sm:text-xs font-mono text-[var(--pc-text)]"
                />
              </label>

              {activeEditForm?.webhook_last_delivery_at && (
                <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)]/50 px-3 py-2 text-[11px] flex flex-wrap items-center justify-between gap-2">
                  <span className={activeEditForm.webhook_last_error ? "text-amber-700 dark:text-amber-300" : "text-[var(--pc-text-muted)]"}>
                    Last webhook delivery:{" "}
                    <strong className="font-mono">
                      {activeEditForm.webhook_last_status ? `HTTP ${activeEditForm.webhook_last_status}` : "error"}
                    </strong>
                    {activeEditForm.webhook_last_error ? ` — ${activeEditForm.webhook_last_error}` : " — delivered"}
                  </span>
                  <span className="font-mono text-[var(--pc-text-muted)]">
                    {activeEditForm.webhook_last_delivery_at.slice(0, 19).replace("T", " ")} UTC
                  </span>
                </div>
              )}

              <div className="flex flex-wrap items-center gap-2 pt-0.5">
                <Button type="submit" variant="primary" size="sm" disabled={savingForm}>
                  {savingForm ? "Saving…" : "Save alerts"}
                </Button>
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  disabled={testingForm}
                  onClick={() => void handleTestAlert()}
                >
                  <Send size={13} /> {testingForm ? "Sending…" : "Send test"}
                </Button>
                {activeEditForm?.webhook_secret_configured && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={savingForm}
                    onClick={() => void handleClearWebhookSecret()}
                  >
                    Clear secret
                  </Button>
                )}
                {activeEditForm?.webhook_configured && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={savingForm}
                    onClick={() => void handleClearWebhook()}
                  >
                    Clear webhook
                  </Button>
                )}
              </div>
            </form>
          </section>
        </div>
      )}

      {/* TAB 3: WEBHOOKS (Cloud Agent Wake & Local Agent Doorbell) */}
      {activeTab === "webhooks" && (
        <div className="space-y-5">
          <WakeWatcherCard scopes={formScopes} />
        </div>
      )}

      {/* TAB 4: MCP (Endpoint + Tools + Connected OAuth Apps; Local CLI only in local mode) */}
      {activeTab === "mcp" && (
        <div className="space-y-5">
          <section className="pc-card p-4 sm:p-5 space-y-4">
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

            <div className="border-t border-[var(--pc-border)] pt-3.5 space-y-2.5">
              <div className="text-xs font-semibold text-[var(--pc-text-muted)]">
                Available MCP tools ({MCP_TOOLS.length})
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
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
            </div>
          </section>

          {connection.kind === "mcp" && (
            <section className="pc-card p-4 sm:p-5 space-y-4">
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

              <div className="border-t border-[var(--pc-border)] pt-3.5 space-y-3">
                <div className="text-xs font-semibold text-[var(--pc-text-muted)]">
                  Native desktop OAuth callbacks
                </div>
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
            </section>
          )}

          {connection.kind === "local" && (
            <section className="pc-card p-4 sm:p-5 space-y-2.5">
              <div className="flex items-center gap-2 text-sm font-semibold">
                <Terminal size={15} className="text-[var(--pc-accent)] shrink-0" />
                Local CLI &amp; Agent Skill
              </div>
              <p className="text-xs text-[var(--pc-text-muted)]">
                Install the PocketContext Sites skill for local agents running on this machine:
              </p>
              <CopyBox value={SKILL_COMMAND} label="CLI command" />
            </section>
          )}
        </div>
      )}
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
