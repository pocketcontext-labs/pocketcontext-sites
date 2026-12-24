import { useCallback, useEffect, useRef, useState } from "react";
import {
  Activity,
  AlertTriangle,
  Check,
  Copy,
  ExternalLink,
  Eye,
  Globe,
  Mail,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Timer,
  Upload,
  Users,
  X,
} from "lucide-react";
import { api, type ConnectionState } from "../api";
import { message } from "../errors";
import { Button, toast } from "../components/ui/primitives";
import {
  buildAttachDomainAgentPrompt,
  buildEndToEndAgentPrompt,
  type AnalyticsSummary,
  type WorkspaceInfo,
} from "../sites/types";

type Period = "today" | "24h" | "7d" | "30d" | "all";

const PERIODS: { id: Period; label: string }[] = [
  { id: "today", label: "Today" },
  { id: "24h", label: "24h" },
  { id: "7d", label: "7d" },
  { id: "30d", label: "30d" },
  { id: "all", label: "All" },
];

function formatDuration(sec: number): string {
  if (!sec || sec <= 0) return "—";
  if (sec < 60) return `${sec}s`;
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return `${m}m ${s}s`;
}

function RankCard({
  title,
  items,
  activeValue,
  onSelect,
}: {
  title: string;
  items: { label: string; value: number; sub?: string }[];
  activeValue?: string;
  onSelect?: (label: string) => void;
}) {
  const max = Math.max(1, ...items.map((i) => i.value));
  return (
    <div className="pc-card p-4 space-y-3">
      <div className="flex items-center justify-between">
        <h3 className="text-xs font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
          {title}
        </h3>
        <span className="text-[11px] text-[var(--pc-text-muted)]">Hits</span>
      </div>
      {items.length === 0 ? (
        <div className="text-xs text-[var(--pc-text-muted)] py-6 text-center">
          No traffic yet
        </div>
      ) : (
        <div className="space-y-1.5">
          {items.slice(0, 8).map((item) => {
            const pct = Math.max(4, Math.round((item.value / max) * 100));
            const selected = activeValue === item.label;
            return (
              <button
                key={item.label}
                type="button"
                disabled={!onSelect}
                onClick={() => onSelect?.(selected ? "" : item.label)}
                className={`w-full text-left relative overflow-hidden rounded-md px-2.5 py-1.5 text-xs flex items-center justify-between gap-2 transition ${
                  onSelect ? "hover:bg-[var(--pc-surface-subtle)] cursor-pointer" : "cursor-default"
                } ${selected ? "ring-1 ring-[var(--pc-accent)]" : ""}`}
              >
                <div
                  className="absolute inset-y-0 left-0 bg-[var(--pc-accent)]/12 pointer-events-none"
                  style={{ width: `${pct}%` }}
                />
                <span className="relative truncate font-medium text-[var(--pc-text)]">
                  {item.label}
                  {item.sub && (
                    <span className="ml-1.5 text-[11px] font-normal text-[var(--pc-text-muted)]">
                      {item.sub}
                    </span>
                  )}
                </span>
                <span className="relative font-mono text-[11px] font-semibold text-[var(--pc-text)] shrink-0">
                  {item.value.toLocaleString()}
                </span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

export function OverviewView({
  workspace,
  connection,
  onRefreshWorkspace,
  onOpenSiteTab,
}: {
  workspace: WorkspaceInfo | null;
  connection: ConnectionState;
  onRefreshWorkspace: () => Promise<void>;
  onOpenSiteTab: () => void;
}) {
  const [period, setPeriod] = useState<Period>("24h");
  const [filterPath, setFilterPath] = useState("");
  const [filterCountry, setFilterCountry] = useState("");
  const [filterReferrer, setFilterReferrer] = useState("");
  const [summary, setSummary] = useState<AnalyticsSummary | null>(null);
  const [loading, setLoading] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string>("");
  const [uploading, setUploading] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  const loadAnalytics = useCallback(async () => {
    setLoading(true);
    try {
      const data = await api.readAnalyticsSummary({
        period,
        path: filterPath || undefined,
        country: filterCountry || undefined,
        referrer: filterReferrer || undefined,
      });
      setSummary(data);
    } catch {
      // ignore transient error
    } finally {
      setLoading(false);
    }
  }, [period, filterPath, filterCountry, filterReferrer]);

  useEffect(() => {
    void loadAnalytics();
    const id = window.setInterval(() => {
      void loadAnalytics();
    }, 10000);
    return () => window.clearInterval(id);
  }, [loadAnalytics]);

  const mcpUrl =
    connection.kind === "mcp"
      ? connection.url
      : `${window.location.origin}/mcp`;

  const copyText = async (text: string, label: string, key = label) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      toast({ title: `${label} copied` });
      window.setTimeout(() => setCopiedKey((cur) => (cur === key ? "" : cur)), 1800);
    } catch {
      toast({ title: `Could not copy ${label}` });
    }
  };

  const handleQuickUpload = async (files: FileList | null) => {
    if (!files || files.length === 0) return;
    setUploading(true);
    try {
      for (const f of Array.from(files)) {
        await api.uploadMedia(f);
      }
      await onRefreshWorkspace();
      toast({
        title: `${files.length} file${files.length > 1 ? "s" : ""} added to Media Library`,
        description: "Tell your AI agent to use the files you just uploaded.",
      });
    } catch (e) {
      toast({ title: "Upload failed", description: message(e) });
    } finally {
      setUploading(false);
    }
  };

  const hasRelease = Boolean(workspace?.active_release);
  const appHost = workspace?.drop_domain || window.location.host;

  if (workspace && !hasRelease) {
    const starterPrompt = buildEndToEndAgentPrompt(workspace);
    return (
      <div className="max-w-3xl mx-auto space-y-6">
        <div className="pc-card p-6 sm:p-8 space-y-5">
          <div className="inline-flex items-center gap-2 rounded-full bg-[var(--pc-accent)]/12 px-3 py-1 text-xs font-semibold text-[var(--pc-accent)]">
            <Sparkles size={14} /> Ready to publish your first site
          </div>
          <div>
            <h1 className="text-2xl font-semibold tracking-tight">
              Launch your site with your AI agent
            </h1>
            <p className="text-sm text-[var(--pc-text-muted)] mt-1.5">
              Build and preview your site locally with your agent, publish a release here via MCP,
              and connect your custom domain on Drop to go live. First-party analytics and your{" "}
              <code className="font-mono">/contact</code> form are already wired.
            </p>
          </div>

          <div className="rounded-xl border border-amber-500/30 bg-amber-500/8 p-4 flex items-start gap-3">
            <ShieldCheck size={18} className="text-amber-700 dark:text-amber-300 shrink-0 mt-0.5" />
            <div className="text-xs leading-relaxed space-y-1">
              <div className="font-semibold text-[var(--pc-text)]">
                Custom domain required to serve your site publicly
              </div>
              <p className="text-[var(--pc-text-muted)]">
                This Drop address (<code className="font-mono">{appHost}</code>) is strictly your{" "}
                <strong>private PocketContext Sites app &amp; MCP</strong>. For domain security and
                accountability, PocketContext Sites never serves public websites or previews on
                Drop&apos;s shared app domain. Preview locally with your agent while building, then
                attach your own domain on Drop to go live.
              </p>
            </div>
          </div>

          <div className="space-y-2">
            <div className="text-xs font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
              1. Connect Sites MCP Server (OAuth 2.1) &amp; build locally
            </div>
            <div className="flex flex-col sm:flex-row sm:items-center gap-2 rounded-lg border border-[var(--pc-border-strong)] bg-[var(--pc-surface-subtle)] px-3 py-2">
              <code className="flex-1 min-w-0 break-all text-xs sm:text-sm font-mono">
                {mcpUrl}
              </code>
              <Button
                variant="primary"
                size="sm"
                onClick={() => void copyText(mcpUrl, "MCP URL", "mcp")}
              >
                {copiedKey === "mcp" ? <Check size={14} /> : <Copy size={14} />}
                {copiedKey === "mcp" ? "Copied" : "Copy MCP URL"}
              </Button>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--pc-text-muted)] pt-0.5">
              <span>
                Using an agent connected to both <strong>Sites MCP</strong> and{" "}
                <strong>Drop MCP</strong>?
              </span>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => void copyText(starterPrompt, "Agent workflow prompt", "starter")}
              >
                {copiedKey === "starter" ? <Check size={13} /> : <Copy size={13} />}
                {copiedKey === "starter" ? "Prompt copied" : "Copy end-to-end agent prompt"}
              </Button>
            </div>
          </div>

          <div className="space-y-2">
            <div className="text-xs font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
              2. Optional: Drop photos or CV for your agent ({workspace.media_count} uploaded)
            </div>
            <div
              onDragOver={(e) => e.preventDefault()}
              onDrop={(e) => {
                e.preventDefault();
                void handleQuickUpload(e.dataTransfer.files);
              }}
              className="rounded-xl border border-dashed border-[var(--pc-border-strong)] bg-[var(--pc-surface-subtle)]/50 p-5 text-center space-y-2"
            >
              <Upload size={20} className="mx-auto text-[var(--pc-text-muted)]" />
              <div className="text-sm font-medium">
                Drop headshot.jpg, cv.pdf, or brand assets here
              </div>
              <div className="text-xs text-[var(--pc-text-muted)]">
                Your agent reads them via <code className="font-mono">media.list</code> and binds them cleanly into your release.
              </div>
              <input
                ref={fileRef}
                type="file"
                multiple
                className="hidden"
                onChange={(e) => void handleQuickUpload(e.target.files)}
              />
              <Button
                variant="secondary"
                size="sm"
                disabled={uploading}
                onClick={() => fileRef.current?.click()}
              >
                {uploading ? "Uploading..." : "Choose files"}
              </Button>
            </div>
          </div>

          <div className="space-y-2 pt-2 border-t border-[var(--pc-border)]">
            <div className="text-xs font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
              3. Required to go live: Attach your custom domain on Drop
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex items-start gap-2 text-xs text-[var(--pc-text-muted)] max-w-lg min-w-0">
                <Globe size={14} className="shrink-0 mt-0.5" />
                {workspace.custom_domain ? (
                  <span className="min-w-0 break-words">
                    Custom domain active:{" "}
                    <a
                      href={workspace.site_url}
                      target="_blank"
                      rel="noreferrer"
                      className="font-mono font-semibold text-[var(--pc-accent)] hover:underline"
                    >
                      {workspace.custom_domain}
                    </a>
                  </span>
                ) : (
                  <span>
                    No custom domain attached yet. Connect your own domain in Drop Console or via
                    Drop MCP (requires positive Drop credits, no overdraft).
                  </span>
                )}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {workspace.manage_url && (
                  <a
                    href={workspace.manage_url}
                    target="_blank"
                    rel="noreferrer"
                    className={`pc-btn pc-btn--sm ${
                      workspace.custom_domain ? "pc-btn--secondary" : "pc-btn--primary"
                    }`}
                  >
                    {workspace.custom_domain ? "Manage domain on Drop" : "Attach domain on Drop"}{" "}
                    <ExternalLink size={13} />
                  </a>
                )}
                <Button variant="ghost" size="sm" onClick={onOpenSiteTab}>
                  Open Media &amp; Releases
                </Button>
              </div>
            </div>
          </div>
        </div>
      </div>
    );
  }

  const series = summary?.timeseries || [];
  const maxPV = Math.max(1, ...series.map((p) => p.pageviews));
  const hasFilters = Boolean(filterPath || filterCountry || filterReferrer);
  const attachDomainPrompt = buildAttachDomainAgentPrompt(workspace);

  return (
    <div className="space-y-5">
      {/* Persistent action callout when a release is published without a custom domain */}
      {workspace && hasRelease && !workspace.custom_domain && (
        <div className="pc-card p-4 sm:p-5 border-amber-500/40 bg-amber-500/8 space-y-3">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex items-start gap-3 max-w-2xl">
              <AlertTriangle
                size={18}
                className="text-amber-700 dark:text-amber-300 shrink-0 mt-0.5"
              />
              <div className="space-y-1">
                <div className="text-sm font-semibold text-[var(--pc-text)]">
                  Release v{workspace.active_release?.version} is ready — attach a custom domain to go live
                </div>
                <p className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
                  Your files are stored safely, but{" "}
                  <code className="font-mono">{appHost}</code> is reserved strictly for your
                  private PocketContext Sites app and MCP. For security and domain accountability,
                  PocketContext Sites never serves public websites or previews on Drop&apos;s shared
                  app domain. Preview locally with your agent, then attach your custom domain on
                  Drop (requires positive Drop credits) or ask your Drop-connected agent to
                  configure DNS.
                </p>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {workspace.manage_url && (
                <a
                  href={workspace.manage_url}
                  target="_blank"
                  rel="noreferrer"
                  className="pc-btn pc-btn--primary pc-btn--sm"
                >
                  Attach domain on Drop <ExternalLink size={13} />
                </a>
              )}
              <Button
                variant="secondary"
                size="sm"
                onClick={() =>
                  void copyText(attachDomainPrompt, "Drop MCP domain prompt", "domain-prompt")
                }
              >
                {copiedKey === "domain-prompt" ? <Check size={13} /> : <Copy size={13} />}
                {copiedKey === "domain-prompt" ? "Prompt copied" : "Copy agent DNS prompt"}
              </Button>
            </div>
          </div>
        </div>
      )}

      {/* Top status + period bar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2.5">
          {workspace?.site_url ? (
            <a
              href={workspace.site_url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-2 rounded-full border border-[var(--pc-border-strong)] bg-[var(--pc-surface)] px-3 py-1 text-xs font-semibold hover:border-[var(--pc-accent)]"
            >
              <span className="h-2 w-2 rounded-full bg-emerald-500" />
              {workspace.custom_domain}
              <ExternalLink size={12} className="opacity-70" />
            </a>
          ) : workspace?.manage_url ? (
            <a
              href={workspace.manage_url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-2 rounded-full border border-amber-500/40 bg-amber-500/10 px-3 py-1 text-xs font-semibold text-amber-800 dark:text-amber-300 hover:border-amber-500"
            >
              <span className="h-2 w-2 rounded-full bg-amber-500" />
              Domain required to go live
              <ExternalLink size={12} className="opacity-75" />
            </a>
          ) : (
            <span className="inline-flex items-center gap-2 rounded-full border border-amber-500/40 bg-amber-500/10 px-3 py-1 text-xs font-semibold text-amber-800 dark:text-amber-300">
              <Globe size={12} /> Domain required to go live
            </span>
          )}

          {workspace?.active_release && (
            <button
              type="button"
              onClick={onOpenSiteTab}
              className="rounded-full bg-[var(--pc-surface-subtle)] px-2.5 py-1 text-xs font-mono text-[var(--pc-text-muted)] hover:text-[var(--pc-text)]"
            >
              v{workspace.active_release.version} · {workspace.active_release.file_count} files
            </button>
          )}

          <div className="inline-flex items-center gap-1.5 rounded-full bg-emerald-500/12 px-3 py-1 text-xs font-semibold text-emerald-700 dark:text-emerald-300">
            <span className="h-2 w-2 rounded-full bg-emerald-500 animate-pulse" />
            {summary?.live_visitors ?? workspace?.live_visitors ?? 0} live (5m)
          </div>
        </div>

        <div className="flex items-center gap-2">
          <div className="inline-flex rounded-lg border border-[var(--pc-border-strong)] bg-[var(--pc-surface)] p-0.5">
            {PERIODS.map((p) => (
              <button
                key={p.id}
                type="button"
                onClick={() => setPeriod(p.id)}
                className={`px-2.5 py-1 text-xs font-medium rounded-md transition ${
                  period === p.id
                    ? "bg-[var(--pc-accent)] text-[var(--pc-accent-text)]"
                    : "text-[var(--pc-text-muted)] hover:text-[var(--pc-text)]"
                }`}
              >
                {p.label}
              </button>
            ))}
          </div>
          <Button
            variant="ghost"
            size="icon"
            title="Refresh analytics"
            onClick={() => void loadAnalytics()}
          >
            <RefreshCw size={15} className={loading ? "animate-spin" : ""} />
          </Button>
        </div>
      </div>

      {/* Active filter chips */}
      {hasFilters && (
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="text-[var(--pc-text-muted)]">Filtered by:</span>
          {filterPath && (
            <button
              type="button"
              onClick={() => setFilterPath("")}
              className="inline-flex items-center gap-1 rounded-full bg-[var(--pc-accent)]/15 px-2.5 py-0.5 font-medium text-[var(--pc-accent)]"
            >
              Page: {filterPath} <X size={12} />
            </button>
          )}
          {filterReferrer && (
            <button
              type="button"
              onClick={() => setFilterReferrer("")}
              className="inline-flex items-center gap-1 rounded-full bg-[var(--pc-accent)]/15 px-2.5 py-0.5 font-medium text-[var(--pc-accent)]"
            >
              Referrer: {filterReferrer} <X size={12} />
            </button>
          )}
          {filterCountry && (
            <button
              type="button"
              onClick={() => setFilterCountry("")}
              className="inline-flex items-center gap-1 rounded-full bg-[var(--pc-accent)]/15 px-2.5 py-0.5 font-medium text-[var(--pc-accent)]"
            >
              Country: {filterCountry} <X size={12} />
            </button>
          )}
        </div>
      )}

      {/* 4 KPI cards */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <div className="pc-card p-4">
          <div className="flex items-center justify-between text-xs text-[var(--pc-text-muted)]">
            <span>Unique Visitors</span>
            <Users size={14} />
          </div>
          <div className="text-2xl font-semibold mt-1.5 font-mono">
            {(summary?.visitors ?? 0).toLocaleString()}
          </div>
        </div>
        <div className="pc-card p-4">
          <div className="flex items-center justify-between text-xs text-[var(--pc-text-muted)]">
            <span>Pageviews</span>
            <Eye size={14} />
          </div>
          <div className="text-2xl font-semibold mt-1.5 font-mono">
            {(summary?.pageviews ?? 0).toLocaleString()}
          </div>
        </div>
        <div className="pc-card p-4">
          <div className="flex items-center justify-between text-xs text-[var(--pc-text-muted)]">
            <span>Bounce / Avg Time</span>
            <Timer size={14} />
          </div>
          <div className="text-2xl font-semibold mt-1.5 font-mono">
            {summary?.bounce_rate ?? 0}%
            <span className="text-sm font-normal text-[var(--pc-text-muted)] ml-2">
              {formatDuration(summary?.avg_duration_sec ?? 0)}
            </span>
          </div>
        </div>
        <div className="pc-card p-4">
          <div className="flex items-center justify-between text-xs text-[var(--pc-text-muted)]">
            <span>Form Leads</span>
            <Mail size={14} />
          </div>
          <div className="text-2xl font-semibold mt-1.5 font-mono">
            {(summary?.form_submissions ?? 0).toLocaleString()}
          </div>
        </div>
      </div>

      {/* Rybbit-style bar timeseries chart */}
      <div className="pc-card p-4 space-y-3">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 text-xs font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
            <Activity size={14} /> Traffic Over Time
          </div>
          {summary && summary.live_pages.length > 0 && (
            <div className="text-xs text-[var(--pc-text-muted)] truncate">
              Active now:{" "}
              {summary.live_pages
                .slice(0, 3)
                .map((lp) => `${lp.path} (${lp.visitors})`)
                .join(" · ")}
            </div>
          )}
        </div>
        {series.length === 0 ? (
          <div className="h-36 flex items-center justify-center text-xs text-[var(--pc-text-muted)] text-center px-4">
            {workspace?.custom_domain
              ? "Visit your live site to see real-time traffic appear here."
              : "Attach your custom domain on Drop to go live and start collecting analytics."}
          </div>
        ) : (
          <div className="h-40 flex items-end gap-1 pt-4">
            {series.map((pt) => {
              const h = Math.max(4, Math.round((pt.pageviews / maxPV) * 100));
              return (
                <div
                  key={pt.ts}
                  className="flex-1 min-w-[4px] flex flex-col items-center gap-1 group"
                  title={`${pt.label}: ${pt.pageviews} pageviews, ${pt.visitors} visitors`}
                >
                  <div className="w-full h-32 flex items-end">
                    <div
                      className="w-full rounded-t bg-[var(--pc-accent)]/80 group-hover:bg-[var(--pc-accent)] transition-all"
                      style={{ height: `${h}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
        {series.length > 1 && (
          <div className="flex justify-between text-[11px] font-mono text-[var(--pc-text-muted)]">
            <span>{series[0]?.label}</span>
            <span>{series[Math.floor(series.length / 2)]?.label}</span>
            <span>{series[series.length - 1]?.label}</span>
          </div>
        )}
      </div>

      {/* Breakdown grid */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        <RankCard
          title="Top Pages"
          activeValue={filterPath}
          onSelect={setFilterPath}
          items={(summary?.top_pages || []).map((p) => ({
            label: p.path,
            value: p.pageviews,
            sub: `${p.visitors} uniq`,
          }))}
        />
        <RankCard
          title="Referrers"
          activeValue={filterReferrer}
          onSelect={setFilterReferrer}
          items={(summary?.referrers || []).map((r) => ({
            label: r.name,
            value: r.count,
          }))}
        />
        <RankCard
          title="Countries"
          activeValue={filterCountry}
          onSelect={setFilterCountry}
          items={(summary?.countries || []).map((c) => ({
            label: c.name,
            value: c.count,
          }))}
        />
        <RankCard
          title="Devices & Browsers"
          items={[
            ...(summary?.devices || []).map((d) => ({
              label: d.name,
              value: d.count,
              sub: "device",
            })),
            ...(summary?.browsers || []).slice(0, 4).map((b) => ({
              label: b.name,
              value: b.count,
              sub: "browser",
            })),
          ]}
        />
      </div>

      {summary && summary.custom_events.length > 0 && (
        <RankCard
          title="Custom Events & Conversions"
          items={summary.custom_events.map((e) => ({
            label: e.name,
            value: e.count,
          }))}
        />
      )}
    </div>
  );
}
