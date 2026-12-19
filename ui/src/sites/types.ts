export interface SiteSettings {
  active_release_id: string;
  analytics_enabled: boolean;
  analytics_inject_script: boolean;
  analytics_retention_days: number;
  clean_urls: boolean;
  resend_configured: boolean;
  resend_from_email?: string;
  mcp_redirect_exceptions?: string[];
  revision: number;
}

export interface SiteRelease {
  id: string;
  version: number;
  status: "draft" | "published" | "archived";
  message: string;
  file_count: number;
  total_bytes: number;
  manifest_sha256: string;
  parent_release_id?: string;
  actor: string;
  reported_agent?: string;
  published_at?: string;
  created: string;
  active: boolean;
}

export interface SiteFile {
  id: string;
  release_id: string;
  path: string;
  sha256: string;
  content_type: string;
  size_bytes: number;
  is_html: boolean;
}

export interface SiteMedia {
  id: string;
  filename: string;
  suggested_path: string;
  sha256: string;
  content_type: string;
  size_bytes: number;
  width?: number;
  height?: number;
  alt_text?: string;
  preview_url: string;
  created: string;
}

export interface SiteRedirect {
  id: string;
  source_path: string;
  destination: string;
  status_code: number;
  enabled: boolean;
  created: string;
  updated: string;
}

export interface SiteForm {
  id: string;
  slug: string;
  name: string;
  enabled: boolean;
  honeypot_field: string;
  min_submit_ms: number;
  require_challenge?: boolean;
  blocked_domains?: string[];
  success_redirect?: string;
  webhook_configured: boolean;
  webhook_secret_configured?: boolean;
  notify_webhook_format: string;
  notify_email_to?: string;
  webhook_last_status?: number;
  webhook_last_error?: string;
  webhook_last_delivery_at?: string;
  endpoint_path: string;
  challenge_path?: string;
  submissions_count?: number;
  unread_count?: number;
  created: string;
}

export interface SiteSubmission {
  id: string;
  form_id: string;
  form_slug: string;
  status: "unread" | "read" | "archived" | "spam";
  sender_name?: string;
  sender_email?: string;
  summary?: string;
  payload: Record<string, unknown>;
  page_path?: string;
  country?: string;
  spam_reason?: string;
  created: string;
}

export interface WorkspaceInfo {
  drop_app_id?: string;
  custom_domain?: string;
  drop_domain?: string;
  site_url?: string;
  app_url: string;
  manage_url?: string;
  support_url?: string;
  public_status?:
    | "live"
    | "awaiting_release"
    | "awaiting_custom_domain"
    | "awaiting_release_and_domain";
  public_serving_notice?: string;
  active_release?: SiteRelease;
  release_count: number;
  media_count: number;
  redirect_count: number;
  unread_submissions: number;
  total_submissions: number;
  live_visitors: number;
  settings: SiteSettings;
  forms: SiteForm[];
  local_blob_bytes: number;
  local_blob_count: number;
}

export function buildEndToEndAgentPrompt(workspace: WorkspaceInfo | null): string {
  const appRef = workspace?.drop_app_id ? ` (Drop app ${workspace.drop_app_id})` : "";
  return [
    "Build my static website locally and start a local preview server so I can review it in my browser first.",
    "Once I approve, inspect my PocketContext Sites workspace (`sites_read` workspace.info and media.list) and publish it with `sites_write` (`release.publish`).",
    `Note that the Drop URL is strictly the private PocketContext Sites app & MCP only — if no custom domain is attached yet, use the PocketContext Drop MCP${appRef} to check my credits and custom domain status, ask me which domain to use, call \`custom_domain.set\`, give me the exact DNS records to add, and verify with \`custom_domain.check\` until the site is live.`,
  ].join(" ");
}

export function buildAttachDomainAgentPrompt(workspace: WorkspaceInfo | null): string {
  const appRef = workspace?.drop_app_id
    ? ` for Drop app ${workspace.drop_app_id}`
    : "";
  return [
    `My PocketContext Sites release is ready${appRef}, but no custom domain is attached yet.`,
    "Using the PocketContext Drop MCP, check my credits (`drop_read` what='credits') and custom domain status (`drop_read` what='custom_domain'), ask me which domain I want to attach, call `custom_domain.set`, give me the exact DNS records to add at my DNS provider, and run `custom_domain.check` until HTTPS is live.",
  ].join(" ");
}

export interface AnalyticsPoint {
  ts: number;
  label: string;
  pageviews: number;
  visitors: number;
}

export interface AnalyticsRank {
  name: string;
  count: number;
}

export interface AnalyticsPageRank {
  path: string;
  pageviews: number;
  visitors: number;
}

export interface AnalyticsSummary {
  period: string;
  live_visitors: number;
  live_pages: { path: string; visitors: number }[];
  visitors: number;
  pageviews: number;
  sessions: number;
  bounce_rate: number;
  avg_duration_sec: number;
  form_submissions: number;
  timeseries: AnalyticsPoint[];
  top_pages: AnalyticsPageRank[];
  referrers: AnalyticsRank[];
  countries: AnalyticsRank[];
  devices: AnalyticsRank[];
  os: AnalyticsRank[];
  browsers: AnalyticsRank[];
  utm_sources: AnalyticsRank[];
  custom_events: AnalyticsRank[];
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB"];
  let idx = 0;
  let n = bytes;
  while (n >= 1024 && idx < units.length - 1) {
    n /= 1024;
    idx++;
  }
  return `${n >= 10 || idx === 0 ? Math.round(n) : n.toFixed(1)} ${units[idx]}`;
}
