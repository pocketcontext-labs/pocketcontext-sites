import { useCallback, useEffect, useState } from "react";
import {
  Archive,
  Bell,
  Copy,
  Inbox,
  Mail,
  Plus,
  RefreshCw,
  Send,
  ShieldAlert,
} from "lucide-react";
import { api } from "../api";
import { message } from "../errors";
import { Button, Switch, toast } from "../components/ui/primitives";
import type { SiteForm, SiteSubmission } from "../sites/types";

type MailboxTab = "inbox" | "all_mail" | "spam";

const TRACKING_KEYS = new Set([
  "utm_source",
  "utm_medium",
  "utm_campaign",
  "utm_content",
  "utm_term",
  "gclid",
  "fbclid",
  "referrer",
]);

const FIELD_PRIORITY: Record<string, number> = {
  message: 1,
  notes: 2,
  body: 3,
  comment: 4,
  inquiry: 5,
  subject: 6,
  main_problem: 10,
  business_name: 11,
  business_type: 12,
  property_count: 13,
  phone: 14,
  name: 20,
  email: 21,
};

function formatFieldLabel(key: string): string {
  return key.replace(/[_-]+/g, " ").trim();
}

function partitionPayload(payload: Record<string, unknown> | undefined) {
  const entries = Object.entries(payload || {}).filter(([, v]) => {
    if (v === null || v === undefined) return false;
    if (typeof v === "string" && v.trim() === "") return false;
    return true;
  });

  const primary: [string, unknown][] = [];
  const tracking: [string, unknown][] = [];
  let privacyAccepted = false;

  for (const [k, v] of entries) {
    const lk = k.toLowerCase();
    if (lk === "privacy_consent") {
      privacyAccepted = true;
      continue;
    }
    if (TRACKING_KEYS.has(lk)) {
      tracking.push([k, v]);
    } else {
      primary.push([k, v]);
    }
  }

  primary.sort(([a], [b]) => {
    const pa = FIELD_PRIORITY[a.toLowerCase()] ?? 50;
    const pb = FIELD_PRIORITY[b.toLowerCase()] ?? 50;
    if (pa !== pb) return pa - pb;
    return a.localeCompare(b);
  });

  tracking.sort(([a], [b]) => a.localeCompare(b));
  return { primary, tracking, privacyAccepted };
}

export function InboxView({
  onUnreadChange,
}: {
  onUnreadChange: () => Promise<void>;
}) {
  const [forms, setForms] = useState<SiteForm[]>([]);
  const [submissions, setSubmissions] = useState<SiteSubmission[]>([]);
  const [selectedId, setSelectedId] = useState<string>("");
  const [statusFilter, setStatusFilter] = useState<MailboxTab>("inbox");
  const [formFilter, setFormFilter] = useState<string>("");
  const [loading, setLoading] = useState(false);
  const [showConfig, setShowConfig] = useState(false);

  // New form inputs
  const [newSlug, setNewSlug] = useState("");
  const [newName, setNewName] = useState("");

  // Edit active form alert config
  const [editFormSlug, setEditFormSlug] = useState("contact");
  const [webhookUrl, setWebhookUrl] = useState("");
  const [webhookFormat, setWebhookFormat] = useState("auto");
  const [notifyEmail, setNotifyEmail] = useState("");
  const [savingForm, setSavingForm] = useState(false);

  const activeEditForm = forms.find((f) => f.slug === editFormSlug) || null;

  useEffect(() => {
    setNotifyEmail(activeEditForm?.notify_email_to || "");
    setWebhookFormat(activeEditForm?.notify_webhook_format || "auto");
    setWebhookUrl("");
  }, [editFormSlug, activeEditForm?.notify_email_to, activeEditForm?.notify_webhook_format]);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [fRes, sRes] = await Promise.all([
        api.readForms(),
        api.readSubmissions({
          form_slug: formFilter || undefined,
          status: statusFilter,
          limit: 100,
        }),
      ]);
      const nextItems = sRes.items || [];
      setForms(fRes.items || []);
      setSubmissions(nextItems);
      setSelectedId((prev) => {
        if (prev && nextItems.some((item) => item.id === prev)) return prev;
        return nextItems[0]?.id || "";
      });
    } catch (e) {
      toast({ title: "Could not load inbox", description: message(e) });
    } finally {
      setLoading(false);
    }
  }, [formFilter, statusFilter]);

  useEffect(() => {
    void load();
  }, [load]);

  const selected =
    submissions.find((s) => s.id === selectedId) || submissions[0] || null;

  const handleSelectSubmission = async (sub: SiteSubmission) => {
    setSelectedId(sub.id);
    if (sub.status === "unread") {
      setSubmissions((prev) =>
        prev.map((item) =>
          item.id === sub.id ? { ...item, status: "read" } : item,
        ),
      );
      try {
        await api.updateSubmissionStatus(sub.id, "read");
        await onUnreadChange();
      } catch (e) {
        toast({ title: "Could not mark as read", description: message(e) });
        await load();
      }
    }
  };

  const setStatus = async (
    id: string,
    status: "unread" | "read" | "archived" | "spam",
    toastLabel?: string,
  ) => {
    try {
      await api.updateSubmissionStatus(id, status);
      await load();
      await onUnreadChange();
      toast({ title: toastLabel || `Marked as ${status}` });
    } catch (e) {
      toast({ title: "Update failed", description: message(e) });
    }
  };

  const handleCreateForm = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newSlug.trim()) return;
    try {
      await api.createForm({
        slug: newSlug.trim().toLowerCase(),
        name: newName.trim() || undefined,
      });
      setNewSlug("");
      setNewName("");
      await load();
      toast({ title: "Form endpoint created" });
    } catch (err) {
      toast({ title: "Could not create form", description: message(err) });
    }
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
      await api.updateForm(patch);
      setWebhookUrl("");
      await load();
      toast({ title: "Alert settings saved" });
    } catch (err) {
      toast({ title: "Could not save alerts", description: message(err) });
    } finally {
      setSavingForm(false);
    }
  };

  const handleClearWebhook = async () => {
    setSavingForm(true);
    try {
      await api.updateForm({ slug: editFormSlug, notify_webhook_url: "" });
      setWebhookUrl("");
      await load();
      toast({ title: "Webhook URL cleared" });
    } catch (err) {
      toast({ title: "Could not clear webhook", description: message(err) });
    } finally {
      setSavingForm(false);
    }
  };

  const handleTestAlert = async () => {
    try {
      const res = await api.testFormAlert(editFormSlug);
      toast({ title: `Test alert sent (${res.sent.join(", ")})` });
    } catch (err) {
      toast({ title: "Test alert failed", description: message(err) });
    }
  };

  const snippet = `<form method="POST" action="/_s/forms/${editFormSlug}">
  <input type="text" name="_hp" tabindex="-1" autocomplete="off" style="display:none">
  <input type="text" name="name" placeholder="Your name" required>
  <input type="email" name="email" placeholder="you@example.com" required>
  <textarea name="message" placeholder="Message..." required></textarea>
  <button type="submit">Send message</button>
</form>`;

  const payloadView = selected ? partitionPayload(selected.payload) : null;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          {(
            [
              { id: "inbox", label: "Inbox" },
              { id: "all_mail", label: "All Mail" },
              { id: "spam", label: "Spam" },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              onClick={() => {
                setSelectedId("");
                setStatusFilter(tab.id);
              }}
              className={`px-3 py-1.5 rounded-lg text-xs font-medium border transition ${
                statusFilter === tab.id
                  ? "border-[var(--pc-accent)] bg-[var(--pc-accent)]/12 text-[var(--pc-accent)]"
                  : "border-[var(--pc-border)] bg-[var(--pc-surface)] text-[var(--pc-text-muted)]"
              }`}
            >
              {tab.label}
            </button>
          ))}
          {forms.length > 1 && (
            <select
              value={formFilter}
              onChange={(e) => setFormFilter(e.target.value)}
              className="rounded-lg border border-[var(--pc-border-strong)] bg-[var(--pc-surface)] px-2.5 py-1.5 text-xs"
            >
              <option value="">All forms</option>
              {forms.map((f) => (
                <option key={f.id} value={f.slug}>
                  /{f.slug}
                </option>
              ))}
            </select>
          )}
        </div>
        <div className="flex items-center gap-2">
          <Button
            variant={showConfig ? "primary" : "secondary"}
            size="sm"
            onClick={() => setShowConfig((v) => !v)}
          >
            <Bell size={14} /> Forms & Alerts
          </Button>
          <Button variant="ghost" size="icon" onClick={() => void load()} title="Refresh">
            <RefreshCw size={15} className={loading ? "animate-spin" : ""} />
          </Button>
        </div>
      </div>

      {showConfig && (
        <div className="pc-card p-5 space-y-5">
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-5">
            <div className="space-y-3">
              <h3 className="text-sm font-semibold">Form Endpoints</h3>
              <div className="space-y-2">
                {forms.map((f) => (
                  <div
                    key={f.id}
                    className="flex items-center justify-between gap-2 rounded-lg border border-[var(--pc-border)] px-3 py-2 text-xs"
                  >
                    <div className="min-w-0">
                      <div className="font-semibold">{f.name}</div>
                      <code className="font-mono text-[11px] text-[var(--pc-text-muted)]">
                        POST {f.endpoint_path}
                      </code>
                    </div>
                    <div className="flex items-center gap-2">
                      {f.webhook_configured && (
                        <span className="rounded bg-emerald-500/12 px-2 py-0.5 text-[10px] font-semibold text-emerald-700 dark:text-emerald-300">
                          Webhook on
                        </span>
                      )}
                      <Switch
                        checked={f.enabled}
                        aria-label={`Toggle ${f.slug}`}
                        onCheckedChange={(enabled) => {
                          void api.updateForm({ id: f.id, enabled }).then(() => load());
                        }}
                      />
                    </div>
                  </div>
                ))}
              </div>
              <form onSubmit={(e) => void handleCreateForm(e)} className="flex gap-2 pt-1">
                <input
                  value={newSlug}
                  onChange={(e) => setNewSlug(e.target.value)}
                  placeholder="slug (e.g. waitlist)"
                  className="pc-input text-xs flex-1"
                />
                <input
                  value={newName}
                  onChange={(e) => setNewName(e.target.value)}
                  placeholder="Label"
                  className="pc-input text-xs flex-1"
                />
                <Button type="submit" variant="secondary" size="sm">
                  <Plus size={14} /> Add
                </Button>
              </form>
            </div>

            <div className="space-y-3">
              <div className="flex items-center justify-between">
                <h3 className="text-sm font-semibold">Webhook & Email Alerts</h3>
                <select
                  value={editFormSlug}
                  onChange={(e) => setEditFormSlug(e.target.value)}
                  className="rounded border border-[var(--pc-border-strong)] bg-[var(--pc-surface)] px-2 py-1 text-xs font-mono"
                >
                  {forms.map((f) => (
                    <option key={f.id} value={f.slug}>
                      {f.slug}
                    </option>
                  ))}
                </select>
              </div>
              <form onSubmit={(e) => void handleSaveAlerts(e)} className="space-y-2.5">
                <div className="grid grid-cols-1 sm:grid-cols-[1fr_auto] gap-2">
                  <input
                    type="url"
                    value={webhookUrl}
                    onChange={(e) => setWebhookUrl(e.target.value)}
                    placeholder={
                      activeEditForm?.webhook_configured
                        ? "Saved (••••••••) — enter new URL to replace"
                        : "https://hooks.slack.com/... or Discord/ntfy webhook URL (write-only)"
                    }
                    className="pc-input text-xs w-full"
                  />
                  <select
                    value={webhookFormat}
                    onChange={(e) => setWebhookFormat(e.target.value)}
                    aria-label="Webhook format"
                    className="rounded border border-[var(--pc-border-strong)] bg-[var(--pc-surface)] px-2 py-1.5 text-xs font-mono"
                  >
                    <option value="auto">auto</option>
                    <option value="generic">generic</option>
                    <option value="slack">slack</option>
                    <option value="discord">discord</option>
                    <option value="telegram">telegram</option>
                    <option value="ntfy">ntfy</option>
                  </select>
                </div>
                <input
                  type="email"
                  value={notifyEmail}
                  onChange={(e) => setNotifyEmail(e.target.value)}
                  placeholder="Optional Resend alert email (requires Resend key in Settings)"
                  className="pc-input text-xs w-full"
                />
                <div className="flex flex-wrap items-center gap-2">
                  <Button type="submit" variant="primary" size="sm" disabled={savingForm}>
                    Save alerts
                  </Button>
                  <Button variant="secondary" size="sm" onClick={() => void handleTestAlert()}>
                    <Send size={13} /> Send test
                  </Button>
                  {activeEditForm?.webhook_configured && (
                    <Button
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

              <div className="pt-2">
                <div className="flex items-center justify-between text-[11px] text-[var(--pc-text-muted)] mb-1">
                  <span>Zero-JS HTML snippet</span>
                  <button
                    type="button"
                    className="inline-flex items-center gap-1 hover:text-[var(--pc-text)]"
                    onClick={() => {
                      void navigator.clipboard.writeText(snippet);
                      toast({ title: "HTML snippet copied" });
                    }}
                  >
                    <Copy size={12} /> Copy
                  </button>
                </div>
                <pre className="rounded-lg bg-[var(--pc-surface-subtle)] p-2.5 text-[11px] font-mono overflow-x-auto">
                  {snippet}
                </pre>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Master-detail Gmail-style inbox */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
        <div className="lg:col-span-5 pc-card divide-y divide-[var(--pc-border)] overflow-hidden">
          {submissions.length === 0 ? (
            <div className="p-8 text-center space-y-1.5">
              <Mail size={22} className="mx-auto text-[var(--pc-text-muted)]" />
              <div className="text-sm font-medium">
                {statusFilter === "inbox"
                  ? "Inbox zero"
                  : statusFilter === "spam"
                    ? "No spam messages"
                    : "No messages yet"}
              </div>
              <div className="text-xs text-[var(--pc-text-muted)]">
                {statusFilter === "inbox"
                  ? "All messages have been archived. View them anytime in All Mail."
                  : <>Submissions sent to <code className="font-mono">POST /_s/forms/contact</code> appear here immediately.</>}
              </div>
            </div>
          ) : (
            submissions.map((sub) => {
              const active = selected?.id === sub.id;
              const isUnread = sub.status === "unread";
              return (
                <button
                  key={sub.id}
                  type="button"
                  onClick={() => void handleSelectSubmission(sub)}
                  className={`w-full text-left p-3.5 transition hover:bg-[var(--pc-surface-subtle)] ${
                    active ? "bg-[var(--pc-accent)]/8" : ""
                  }`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      {isUnread && (
                        <span className="h-2 w-2 rounded-full bg-[var(--pc-accent)] shrink-0" />
                      )}
                      <span
                        className={`text-sm truncate ${
                          isUnread
                            ? "font-semibold text-[var(--pc-text)]"
                            : "font-medium text-[var(--pc-text-muted)]"
                        }`}
                      >
                        {sub.sender_name || sub.sender_email || "Anonymous"}
                      </span>
                    </div>
                    <span className="text-[11px] font-mono text-[var(--pc-text-muted)] shrink-0">
                      {sub.created.slice(0, 16).replace("T", " ")}
                    </span>
                  </div>
                  <div
                    className={`text-xs truncate mt-1 ${
                      isUnread
                        ? "text-[var(--pc-text)] font-medium"
                        : "text-[var(--pc-text-muted)]"
                    }`}
                  >
                    {sub.summary || "(empty message)"}
                  </div>
                  <div className="flex items-center gap-2 mt-1.5 text-[11px] text-[var(--pc-text-muted)]">
                    <span className="rounded bg-[var(--pc-surface-subtle)] px-1.5 py-0.5 font-mono">
                      /{sub.form_slug}
                    </span>
                    {sub.country && sub.country !== "XX" && <span>{sub.country}</span>}
                    {statusFilter === "all_mail" && sub.status === "archived" && (
                      <span className="rounded border border-[var(--pc-border)] px-1.5 py-0.5 text-[10px]">
                        Archived
                      </span>
                    )}
                  </div>
                </button>
              );
            })
          )}
        </div>

        <div className="lg:col-span-7 pc-card p-5">
          {!selected || !payloadView ? (
            <div className="py-12 text-center text-xs text-[var(--pc-text-muted)]">
              Select a message to inspect its details.
            </div>
          ) : (
            <div className="space-y-4">
              <div className="flex flex-wrap items-start justify-between gap-3 pb-3 border-b border-[var(--pc-border)]">
                <div>
                  <h2 className="text-base font-semibold">
                    {selected.sender_name || selected.sender_email || "Form submission"}
                  </h2>
                  <div className="flex flex-wrap items-center gap-2 text-xs text-[var(--pc-text-muted)] mt-0.5">
                    {selected.sender_email && (
                      <a
                        href={`mailto:${selected.sender_email}`}
                        className="text-[var(--pc-accent)] font-medium hover:underline"
                      >
                        {selected.sender_email}
                      </a>
                    )}
                    <span>·</span>
                    <span className="font-mono">/{selected.form_slug}</span>
                    {selected.page_path && (
                      <>
                        <span>from</span>
                        <span className="font-mono">{selected.page_path}</span>
                      </>
                    )}
                    {selected.country && selected.country !== "XX" && (
                      <span>· {selected.country}</span>
                    )}
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  {selected.status === "spam" ? (
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => void setStatus(selected.id, "unread", "Moved to Inbox")}
                    >
                      <Inbox size={14} /> Not spam
                    </Button>
                  ) : (
                    <>
                      {selected.status === "archived" ? (
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => void setStatus(selected.id, "read", "Moved to Inbox")}
                        >
                          <Inbox size={14} /> Move to Inbox
                        </Button>
                      ) : (
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => void setStatus(selected.id, "archived", "Archived")}
                        >
                          <Archive size={14} /> Archive
                        </Button>
                      )}
                      {selected.status !== "unread" && (
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() =>
                            void setStatus(selected.id, "unread", "Marked as unread")
                          }
                        >
                          <Mail size={14} /> Mark as unread
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => void setStatus(selected.id, "spam", "Marked as spam")}
                      >
                        <ShieldAlert size={14} /> Spam
                      </Button>
                    </>
                  )}
                </div>
              </div>

              <div className="space-y-2.5">
                {payloadView.primary.map(([k, v]) => (
                  <div
                    key={k}
                    className="rounded-lg bg-[var(--pc-surface-subtle)]/60 p-3 space-y-1"
                  >
                    <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
                      {formatFieldLabel(k)}
                    </div>
                    <div className="text-sm whitespace-pre-wrap break-words">
                      {typeof v === "string" ? v : JSON.stringify(v)}
                    </div>
                  </div>
                ))}
              </div>

              {payloadView.tracking.length > 0 && (
                <div className="pt-2 border-t border-[var(--pc-border)] space-y-2">
                  <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
                    Campaign & Source
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                    {payloadView.tracking.map(([k, v]) => (
                      <div
                        key={k}
                        className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface)] px-3 py-2 space-y-0.5"
                      >
                        <div className="text-[10px] font-semibold uppercase tracking-wider text-[var(--pc-text-muted)]">
                          {formatFieldLabel(k)}
                        </div>
                        <div className="text-xs font-mono break-all text-[var(--pc-text)]">
                          {typeof v === "string" ? v : JSON.stringify(v)}
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {payloadView.privacyAccepted && (
                <div className="text-[11px] text-[var(--pc-text-muted)] pt-1">
                  Privacy consent: accepted
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
