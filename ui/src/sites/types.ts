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
  success_redirect?: string;
  webhook_configured: boolean;
  notify_webhook_format: string;
  notify_email_to?: string;
  endpoint_path: string;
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
  custom_domain?: string;
  drop_domain?: string;
  site_url?: string;
  studio_url: string;
  manage_url?: string;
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
