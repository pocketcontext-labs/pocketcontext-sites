import { useCallback, useEffect, useState } from "react";
import {
  Archive,
  Bell,
  Copy,
  Inbox,
  Mail,
  Plus,
  RefreshCw,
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
  onOpenNotifications,
}: {
  onUnreadChange: () => Promise<void>;
  onOpenNotifications?: () => void;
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

  // Selected form for snippet/status preview
  const [editFormSlug, setEditFormSlug] = useState("contact");
  const [hpDraft, setHpDraft] = useState("_hp");
  const [minMsDraft, setMinMsDraft] = useState("1500");
  const [blockedDraft, setBlockedDraft] = useState("");
  const [savingSpam, setSavingSpam] = useState(false);

  const activeEditForm = forms.find((f) => f.slug === editFormSlug) || null;

  useEffect(() => {
    if (!activeEditForm) return;
    setHpDraft(activeEditForm.honeypot_field || "_hp");
    setMinMsDraft(String(activeEditForm.min_submit_ms ?? 1500));
    setBlockedDraft((activeEditForm.blocked_domains || []).join("\n"));
  }, [
    activeEditForm?.id,
    activeEditForm?.honeypot_field,
    activeEditForm?.min_submit_ms,
    activeEditForm?.blocked_domains?.join("\n"),
  ]);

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

  const handleSaveSpamConfig = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeEditForm) return;
    const ms = Math.max(0, Math.min(60000, Number.parseInt(minMsDraft, 10) || 0));
    setSavingSpam(true);
    try {
      await api.updateForm({
        id: activeEditForm.id,
        honeypot_field: hpDraft.trim() || "_hp",
        min_submit_ms: ms,
        blocked_domains: blockedDraft,
      });
      await load();
      toast({ title: "Spam protection saved" });
    } catch (err) {
      toast({ title: "Could not save spam settings", description: message(err) });
    } finally {
      setSavingSpam(false);
    }
  };

  const hpFieldName = activeEditForm?.honeypot_field || "_hp";
  const snippet = activeEditForm?.require_challenge
    ? `<form id="contact-form">
  <div style="position:absolute;left:-9999px;width:1px;height:1px;overflow:hidden" aria-hidden="true">
    <input type="text" name="${hpFieldName}" tabindex="-1" autocomplete="new-password">
  </div>
  <input type="text" name="name" placeholder="Your name" required>
  <input type="email" name="email" placeholder="you@example.com" required>
  <textarea name="message" placeholder="Message..." required></textarea>
  <button type="submit">Send message</button>
</form>
<script>
(function(){
  const form = document.getElementById("contact-form");
  const ep = ["", "_s", "forms", "${editFormSlug}"].join("/");
  let ch = null;
  const loadCh = () => fetch(ep + "/challenge").then((r) => r.ok ? r.json() : null).catch(() => null);
  const chReady = loadCh().then((c) => { ch = c; });
  async function solve(salt, diff) {
    const enc = new TextEncoder(), full = diff >> 3, rem = diff & 7, mask = rem ? (0xff << (8 - rem)) & 0xff : 0;
    for (let i = 0; ; i++) {
      const b = new Uint8Array(await crypto.subtle.digest("SHA-256", enc.encode(salt + ":" + i)));
      let ok = true;
      for (let j = 0; j < full; j++) if (b[j] !== 0) { ok = false; break; }
      if (ok && (!rem || (b[full] & mask) === 0)) return String(i);
    }
  }
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    await chReady;
    const c = ch || await loadCh();
    const data = Object.fromEntries(new FormData(form));
    if (c) { data._challenge = c.token; data._solution = await solve(c.salt, c.difficulty); }
    const res = await fetch(ep, { method: "POST", headers: { "Content-Type": "application/json", Accept: "application/json" }, body: JSON.stringify(data) });
    if (res.ok) { form.reset(); ch = await loadCh(); }
  });
})();
</script>`
    : `<form method="POST" action="/_s/forms/${editFormSlug}">
  <input type="text" name="${hpFieldName}" tabindex="-1" autocomplete="off" style="display:none">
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
                      {f.require_challenge && (
                        <span className="rounded bg-indigo-500/12 px-2 py-0.5 text-[10px] font-semibold text-indigo-700 dark:text-indigo-300">
                          PoW on
                        </span>
                      )}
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
              <form onSubmit={(e) => void handleCreateForm(e)} className="flex flex-wrap sm:flex-nowrap gap-2 pt-1">
                <input
                  value={newSlug}
                  onChange={(e) => setNewSlug(e.target.value)}
                  placeholder="slug (e.g. waitlist)"
                  className="pc-input text-xs flex-1 min-w-[120px]"
                />
                <input
                  value={newName}
                  onChange={(e) => setNewName(e.target.value)}
                  placeholder="Label"
                  className="pc-input text-xs flex-1 min-w-[120px]"
                />
                <Button type="submit" variant="secondary" size="sm">
                  <Plus size={14} /> Add
                </Button>
              </form>
            </div>

            <div className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-sm font-semibold">Alerts &amp; Embed Snippet</h3>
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
              <div className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)]/40 p-3 flex flex-wrap items-center justify-between gap-3">
                <div className="space-y-0.5 text-xs min-w-0">
                  <div className="font-semibold text-[var(--pc-text)]">
                    Email &amp; webhook notifications
                  </div>
                  <div className="text-[var(--pc-text-muted)]">
                    {activeEditForm?.notify_email_to || activeEditForm?.webhook_configured
                      ? [
                          activeEditForm?.notify_email_to ? `Email: ${activeEditForm.notify_email_to}` : null,
                          activeEditForm?.webhook_configured ? `Webhook (${activeEditForm.notify_webhook_format || "auto"})` : null,
                        ]
                          .filter(Boolean)
                          .join(" · ")
                      : "No email or webhook alerts configured for this form yet."}
                  </div>
                </div>
                {onOpenNotifications && (
                  <Button
                    type="button"
                    variant="secondary"
                    size="sm"
                    onClick={onOpenNotifications}
                  >
                    <Bell size={13} /> Configure notifications
                  </Button>
                )}
              </div>

              {activeEditForm && (
                <form
                  onSubmit={(e) => void handleSaveSpamConfig(e)}
                  className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface-subtle)]/40 p-3 space-y-2.5 text-xs"
                >
                  <div className="flex items-center justify-between gap-2">
                    <div>
                      <div className="font-semibold text-[var(--pc-text)]">
                        Spam protection (Signed PoW challenge)
                      </div>
                      <div className="text-[11px] text-[var(--pc-text-muted)]">
                        Requires a single-use HMAC + SHA-256 challenge and server-enforced delay. Repeat spam senders are auto-blocked.
                      </div>
                    </div>
                    <Switch
                      checked={Boolean(activeEditForm.require_challenge)}
                      aria-label={`Require PoW challenge on ${activeEditForm.slug}`}
                      onCheckedChange={(require_challenge) => {
                        void api
                          .updateForm({ id: activeEditForm.id, require_challenge })
                          .then(() => load());
                      }}
                    />
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                    <label className="space-y-1">
                      <span className="text-[11px] text-[var(--pc-text-muted)]">Honeypot field</span>
                      <input
                        value={hpDraft}
                        onChange={(e) => setHpDraft(e.target.value)}
                        className="pc-input text-xs w-full font-mono"
                        placeholder="company_website"
                      />
                    </label>
                    <label className="space-y-1">
                      <span className="text-[11px] text-[var(--pc-text-muted)]">Min delay (ms)</span>
                      <input
                        type="number"
                        min={0}
                        max={60000}
                        value={minMsDraft}
                        onChange={(e) => setMinMsDraft(e.target.value)}
                        className="pc-input text-xs w-full font-mono"
                      />
                    </label>
                  </div>
                  <label className="block space-y-1">
                    <span className="text-[11px] text-[var(--pc-text-muted)]">
                      Blocked domains or emails (one per line or comma-separated)
                    </span>
                    <textarea
                      rows={2}
                      value={blockedDraft}
                      onChange={(e) => setBlockedDraft(e.target.value)}
                      className="pc-input text-xs w-full font-mono"
                      placeholder="firstleadgen.com&#10;boostleadgen.com"
                    />
                  </label>
                  <div className="flex justify-end">
                    <Button type="submit" variant="secondary" size="sm" disabled={savingSpam}>
                      {savingSpam ? "Saving…" : "Save spam settings"}
                    </Button>
                  </div>
                </form>
              )}

              <div className="pt-1">
                <div className="flex items-center justify-between text-[11px] text-[var(--pc-text-muted)] mb-1">
                  <span>
                    {activeEditForm?.require_challenge
                      ? "Protected JS + PoW snippet"
                      : "Zero-JS HTML snippet"}
                  </span>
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
                    {sub.status === "spam" && sub.spam_reason && (
                      <span className="rounded bg-amber-500/12 px-1.5 py-0.5 text-[10px] font-mono text-amber-700 dark:text-amber-300">
                        {sub.spam_reason}
                      </span>
                    )}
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
                    {selected.status === "spam" && selected.spam_reason && (
                      <span className="rounded bg-amber-500/12 px-1.5 py-0.5 text-[10px] font-mono text-amber-700 dark:text-amber-300">
                        spam: {selected.spam_reason}
                      </span>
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
