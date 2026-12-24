import { cleanup, fireEvent, render, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import { api, pb } from "./api";
import { rememberDropReturn } from "./oauthReturn";

function makeValidJwt(): string {
  const header = btoa(JSON.stringify({ alg: "HS256", typ: "JWT" }));
  const payload = btoa(
    JSON.stringify({ exp: Math.floor(Date.now() / 1000) + 3600 }),
  );
  return `${header}.${payload}.sig`;
}

describe("App Drop SSO callback fragment cleanup", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    pb.authStore.save(makeValidJwt(), {
      id: "owner1",
      collectionId: "users",
      collectionName: "users",
      email: "owner@example.com",
    });

    vi.spyOn(api, "refreshSession").mockResolvedValue(undefined);
    vi.spyOn(api, "connection").mockResolvedValue({
      kind: "mcp",
      url: "https://sites.example.test/mcp",
    });
    vi.spyOn(api, "readWorkspaceInfo").mockResolvedValue({
      drop_domain: "sites.example.test",
      custom_domain: "myportfolio.example",
      site_url: "https://myportfolio.example",
      app_url: "https://sites.example.test",
      release_count: 0,
      media_count: 0,
      redirect_count: 0,
      unread_submissions: 0,
      total_submissions: 0,
      live_visitors: 0,
      local_blob_bytes: 0,
      local_blob_count: 0,
      forms: [],
      settings: {
        active_release_id: "",
        analytics_enabled: true,
        analytics_inject_script: true,
        analytics_retention_days: 30,
        clean_urls: true,
        resend_configured: false,
        mcp_redirect_exceptions: [],
        revision: 1,
      },
    });
    vi.spyOn(api, "readAnalyticsSummary").mockResolvedValue({
      period: "24h",
      live_visitors: 0,
      live_pages: [],
      visitors: 0,
      pageviews: 0,
      sessions: 0,
      bounce_rate: 0,
      avg_duration_sec: 0,
      form_submissions: 0,
      timeseries: [],
      top_pages: [],
      referrers: [],
      countries: [],
      devices: [],
      os: [],
      browsers: [],
      utm_sources: [],
      custom_events: [],
    });
    vi.spyOn(api, "connectedApps").mockResolvedValue([]);
    vi.spyOn(api, "readMedia").mockResolvedValue({ items: [] });
    vi.spyOn(api, "readReleases").mockResolvedValue({
      items: [],
      active_release_id: "",
    });
    vi.spyOn(api, "readRedirects").mockResolvedValue({ items: [] });
    vi.spyOn(api, "readForms").mockResolvedValue({
      items: [
        {
          id: "form1",
          slug: "contact",
          name: "Contact",
          endpoint_path: "/_s/forms/contact",
          enabled: true,
          honeypot_field: "_hp",
          min_submit_ms: 1500,
          webhook_configured: false,
          notify_webhook_format: "auto",
          submissions_count: 0,
          unread_count: 0,
          created: "2026-12-18 00:00:00Z",
        },
      ],
    });
    vi.spyOn(api, "wakeStatus").mockResolvedValue({
      mode: "drop",
      configured: true,
      wake_path: "/.well-known/drop/wake",
      wake_host: "sites.example.test",
      subscribers_total: 0,
      wildcard_subscribers: 0,
      connected_topics: [],
    });
    vi.spyOn(api, "wakeWebhookStatus").mockResolvedValue({
      enabled: false,
      url_configured: false,
      secret_configured: false,
      topics: [],
      last_test_ok: false,
    });
  });

  afterEach(() => {
    cleanup();
    pb.authStore.clear();
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/");
  });

  it("clears Drop callback fragments and restores saved app route", async () => {
    rememberDropReturn("#/site");
    window.history.replaceState(null, "", "/#code=abc123&state=xyz");
    render(<App />);
    await waitFor(() => {
      expect(window.location.hash).toBe("#/site");
    });
  });

  it("renders onboarding card when no release is published yet", async () => {
    window.history.replaceState(null, "", "/#/");
    const { findByText, findByRole } = render(<App />);
    expect(
      await findByText(/Launch your site with your AI agent/i),
    ).toBeInTheDocument();
    expect(
      await findByText(/Custom domain required to serve your site publicly/i),
    ).toBeInTheDocument();
    const openMediaBtn = await findByRole("button", { name: /Open Media & Releases/i });
    expect(openMediaBtn.parentElement).toHaveClass("flex-wrap");
  });

  it("shows domain-required warning instead of Live badge when published without a custom domain", async () => {
    const activeRelease = {
      id: "rel1",
      version: 1,
      status: "published" as const,
      message: "Initial build",
      file_count: 2,
      total_bytes: 1024,
      manifest_sha256: "abc",
      actor: "agent",
      created: "2026-12-11T12:00:00Z",
      active: true,
    };
    vi.spyOn(api, "readWorkspaceInfo").mockResolvedValue({
      drop_app_id: "abc123456789012",
      drop_domain: "sites.example.test",
      custom_domain: "",
      site_url: "",
      app_url: "https://sites.example.test",
      manage_url: "https://drop.example.test/#/apps/abc123456789012?section=custom-domain",
      public_status: "awaiting_custom_domain",
      active_release: activeRelease,
      release_count: 1,
      media_count: 0,
      redirect_count: 0,
      unread_submissions: 0,
      total_submissions: 0,
      live_visitors: 0,
      local_blob_bytes: 1024,
      local_blob_count: 2,
      forms: [],
      settings: {
        active_release_id: "rel1",
        analytics_enabled: true,
        analytics_inject_script: true,
        analytics_retention_days: 30,
        clean_urls: true,
        resend_configured: false,
        mcp_redirect_exceptions: [],
        revision: 2,
      },
    });
    vi.spyOn(api, "readReleases").mockResolvedValue({
      items: [activeRelease],
      active_release_id: "rel1",
    });

    window.history.replaceState(null, "", "/#/");
    const overview = render(<App />);
    expect(
      await overview.findByText(/Release v1 is ready — attach a custom domain to go live/i),
    ).toBeInTheDocument();
    expect(
      await overview.findByText(/Attach your custom domain on Drop to go live and start collecting analytics/i),
    ).toBeInTheDocument();
    cleanup();

    window.history.replaceState(null, "", "/#/site");
    const siteView = render(<App />);
    expect(
      await siteView.findByText(/Ready · Domain required/i),
    ).toBeInTheDocument();
    expect(siteView.queryByText(/^Live$/)).not.toBeInTheDocument();
  });

  it("groups Connect & Settings into General, Notifications, Webhooks, and MCP tabs and hides Local CLI on Drop", async () => {
    window.history.replaceState(null, "", "/#/connect");
    const view = render(<App />);

    expect(await view.findByRole("tab", { name: "General" })).toHaveAttribute("aria-selected", "true");
    expect(view.getByRole("heading", { name: "Custom domain" })).toBeInTheDocument();
    expect(view.getByRole("heading", { name: "Site & analytics settings" })).toBeInTheDocument();

    fireEvent.click(view.getByRole("tab", { name: "Notifications" }));
    expect(await view.findByRole("heading", { name: "Email provider (Resend)" })).toBeInTheDocument();
    expect(view.getByRole("heading", { name: /Form alerts/i })).toBeInTheDocument();

    fireEvent.click(view.getByRole("tab", { name: "Webhooks" }));
    expect(await view.findByRole("heading", { name: "Wake agents automatically" })).toBeInTheDocument();

    fireEvent.click(view.getByRole("tab", { name: "MCP" }));
    expect(await view.findByRole("heading", { name: "Connect via MCP" })).toBeInTheDocument();
    expect(view.getByRole("heading", { name: "Connected apps" })).toBeInTheDocument();
    expect(view.queryByText(/Local CLI & Agent Skill/i)).not.toBeInTheDocument();
  });

  it("opens a Drop-style left navigation drawer from the top-left mobile menu button and closes on Escape, backdrop, close button, or route change", async () => {
    vi.spyOn(api, "readWorkspaceInfo").mockResolvedValue({
      drop_domain: "sites.example.test",
      custom_domain: "myportfolio.example",
      site_url: "https://myportfolio.example",
      app_url: "https://sites.example.test",
      support_url: "https://drop.example.test/#/support",
      release_count: 0,
      media_count: 0,
      redirect_count: 0,
      unread_submissions: 3,
      total_submissions: 3,
      live_visitors: 0,
      local_blob_bytes: 0,
      local_blob_count: 0,
      forms: [],
      settings: {
        active_release_id: "",
        analytics_enabled: true,
        analytics_inject_script: true,
        analytics_retention_days: 30,
        clean_urls: true,
        resend_configured: false,
        mcp_redirect_exceptions: [],
        revision: 1,
      },
    });

    window.history.replaceState(null, "", "/#/");
    const view = render(<App />);

    const openBtn = await view.findByRole("button", { name: "Open navigation" });
    expect(openBtn).toHaveAttribute("aria-expanded", "false");
    expect(openBtn.closest("header")).toHaveClass("sites-mobile-topbar");
    await waitFor(() => {
      expect(openBtn.parentElement?.querySelector(".sites-menu-badge")).toHaveTextContent("3");
    });

    // Open left slide-over drawer
    fireEvent.click(openBtn);
    const dialog = view.getByRole("dialog", { name: "Navigation menu" });
    expect(dialog).toHaveAttribute("data-pc-scroll-lock", "true");
    expect(openBtn).toHaveAttribute("aria-expanded", "true");
    const closeBtn = within(dialog).getByRole("button", { name: "Close navigation" });
    expect(document.activeElement).toBe(closeBtn);
    expect(within(dialog).getByText("owner@example.com")).toBeInTheDocument();
    expect(within(dialog).getByRole("link", { name: /Help & Bug Reports/i })).toBeInTheDocument();

    // Close via Escape
    fireEvent.keyDown(window, { key: "Escape" });
    expect(view.queryByRole("dialog", { name: "Navigation menu" })).not.toBeInTheDocument();

    // Reopen and close via backdrop click
    fireEvent.click(openBtn);
    fireEvent.click(view.getByTestId("mobile-nav-backdrop"));
    expect(view.queryByRole("dialog", { name: "Navigation menu" })).not.toBeInTheDocument();

    // Reopen and close via close button
    fireEvent.click(openBtn);
    fireEvent.click(view.getByRole("button", { name: "Close navigation" }));
    expect(view.queryByRole("dialog", { name: "Navigation menu" })).not.toBeInTheDocument();

    // Reopen and navigate from inside the drawer
    fireEvent.click(openBtn);
    const reopened = view.getByRole("dialog", { name: "Navigation menu" });
    fireEvent.click(within(reopened).getByRole("button", { name: "Site" }));
    expect(view.queryByRole("dialog", { name: "Navigation menu" })).not.toBeInTheDocument();
    expect(window.location.hash).toBe("#/site");
  });
});
