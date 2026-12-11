import { useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowRight,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode2,
  FileText,
  Globe,
  History,
  Image as ImageIcon,
  Plus,
  RotateCcw,
  Trash2,
  Upload,
} from "lucide-react";
import { api, pb } from "../api";
import { message } from "../errors";
import { Button, toast } from "../components/ui/primitives";
import {
  formatBytes,
  type SiteFile,
  type SiteMedia,
  type SiteRedirect,
  type SiteRelease,
  type WorkspaceInfo,
} from "../sites/types";

export function SiteView({
  workspace,
  onRefreshWorkspace,
}: {
  workspace: WorkspaceInfo | null;
  onRefreshWorkspace: () => Promise<void>;
}) {
  const [media, setMedia] = useState<SiteMedia[]>([]);
  const [releases, setReleases] = useState<SiteRelease[]>([]);
  const [redirects, setRedirects] = useState<SiteRedirect[]>([]);
  const [expandedRel, setExpandedRel] = useState<string>("");
  const [releaseFiles, setReleaseFiles] = useState<Record<string, SiteFile[]>>({});
  const [uploading, setUploading] = useState(false);
  const [rollingBack, setRollingBack] = useState<string>("");

  const [srcPath, setSrcPath] = useState("");
  const [destPath, setDestPath] = useState("");
  const [statusCode, setStatusCode] = useState(301);

  const fileInputRef = useRef<HTMLInputElement>(null);

  const load = useCallback(async () => {
    try {
      const [mRes, rRes, redRes] = await Promise.all([
        api.readMedia(),
        api.readReleases(50),
        api.readRedirects(),
      ]);
      setMedia(mRes.items || []);
      setReleases(rRes.items || []);
      setRedirects(redRes.items || []);
    } catch (e) {
      toast({ title: "Could not load site data", description: message(e) });
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const handleUploadFiles = async (files: FileList | null) => {
    if (!files || files.length === 0) return;
    setUploading(true);
    try {
      for (const f of Array.from(files)) {
        await api.uploadMedia(f);
      }
      await Promise.all([load(), onRefreshWorkspace()]);
      toast({
        title: `Uploaded ${files.length} file${files.length > 1 ? "s" : ""}`,
        description: "Your AI agent can bind them directly via media.list.",
      });
    } catch (e) {
      toast({ title: "Upload failed", description: message(e) });
    } finally {
      setUploading(false);
      if (fileInputRef.current) fileInputRef.current.value = "";
    }
  };

  const handleArchiveMedia = async (id: string) => {
    try {
      await api.archiveMedia(id);
      await Promise.all([load(), onRefreshWorkspace()]);
      toast({ title: "Media archived" });
    } catch (e) {
      toast({ title: "Archive failed", description: message(e) });
    }
  };

  const handleToggleFiles = async (relId: string) => {
    if (expandedRel === relId) {
      setExpandedRel("");
      return;
    }
    setExpandedRel(relId);
    if (!releaseFiles[relId]) {
      try {
        const res = await api.readRelease(relId);
        setReleaseFiles((prev) => ({ ...prev, [relId]: res.files || [] }));
      } catch (e) {
        toast({ title: "Could not load release files", description: message(e) });
      }
    }
  };

  const handleRollback = async (rel: SiteRelease) => {
    setRollingBack(rel.id);
    try {
      await api.rollbackRelease(rel.id);
      await Promise.all([load(), onRefreshWorkspace()]);
      toast({
        title: `Rolled back to v${rel.version}`,
        description: "Live domain updated atomically.",
      });
    } catch (e) {
      toast({ title: "Rollback failed", description: message(e) });
    } finally {
      setRollingBack("");
    }
  };

  const handleAddRedirect = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!srcPath.trim() || !destPath.trim()) return;
    try {
      await api.upsertRedirect({
        source_path: srcPath.trim(),
        destination: destPath.trim(),
        status_code: statusCode,
        enabled: true,
      });
      setSrcPath("");
      setDestPath("");
      await Promise.all([load(), onRefreshWorkspace()]);
      toast({ title: "Redirect saved" });
    } catch (err) {
      toast({ title: "Could not save redirect", description: message(err) });
    }
  };

  const handleDeleteRedirect = async (id: string) => {
    try {
      await api.deleteRedirect(id);
      await Promise.all([load(), onRefreshWorkspace()]);
      toast({ title: "Redirect deleted" });
    } catch (err) {
      toast({ title: "Delete failed", description: message(err) });
    }
  };

  return (
    <div className="space-y-6">
      {/* Custom Domain Banner */}
      {!workspace?.custom_domain && (
        <div className="pc-card p-4 flex flex-wrap items-center justify-between gap-3 border-amber-500/40 bg-amber-500/8">
          <div className="flex items-start gap-2.5 text-sm max-w-2xl">
            <Globe size={16} className="text-amber-700 dark:text-amber-300 shrink-0 mt-0.5" />
            <div className="space-y-0.5">
              <div className="font-semibold">Custom domain required to serve your site publicly</div>
              <div className="text-xs text-[var(--pc-text-muted)] leading-relaxed">
                For security and domain accountability, this Drop address is strictly your private
                PocketContext Sites app and MCP — it never serves public static pages or previews.
                Preview locally with your agent, then attach your custom domain in Drop Console or
                via Drop MCP (requires positive Drop credits).
              </div>
            </div>
          </div>
          {workspace?.manage_url && (
            <a
              href={workspace.manage_url}
              target="_blank"
              rel="noreferrer"
              className="pc-btn pc-btn--primary pc-btn--sm"
            >
              Attach domain on Drop <ExternalLink size={13} />
            </a>
          )}
        </div>
      )}

      {/* Media Library */}
      <section className="pc-card p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-base font-semibold">Media Library</h2>
            <p className="text-xs text-[var(--pc-text-muted)]">
              Drop photos, screenshots, or <code className="font-mono">cv.pdf</code> here. Your AI agent reads them via <code className="font-mono">media.list</code> and binds them into releases with zero re-upload.
            </p>
          </div>
          <div>
            <input
              ref={fileInputRef}
              type="file"
              multiple
              className="hidden"
              onChange={(e) => void handleUploadFiles(e.target.files)}
            />
            <Button
              variant="primary"
              size="sm"
              disabled={uploading}
              onClick={() => fileInputRef.current?.click()}
            >
              <Upload size={14} /> {uploading ? "Uploading..." : "Upload files"}
            </Button>
          </div>
        </div>

        <div
          onDragOver={(e) => e.preventDefault()}
          onDrop={(e) => {
            e.preventDefault();
            void handleUploadFiles(e.dataTransfer.files);
          }}
          className="rounded-xl border border-dashed border-[var(--pc-border-strong)] p-4"
        >
          {media.length === 0 ? (
            <div className="py-6 text-center text-xs text-[var(--pc-text-muted)]">
              Drag and drop images, PDFs, or fonts here (up to 25 MiB per file).
            </div>
          ) : (
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
              {media.map((m) => {
                const isImg =
                  m.content_type.startsWith("image/") &&
                  m.content_type !== "image/svg+xml";
                return (
                  <div
                    key={m.id}
                    className="rounded-lg border border-[var(--pc-border)] bg-[var(--pc-surface)] p-3 flex items-center gap-3"
                  >
                    <div className="h-11 w-11 rounded-md bg-[var(--pc-surface-subtle)] flex items-center justify-center overflow-hidden shrink-0">
                      {isImg ? (
                        <AuthThumb url={m.preview_url} alt={m.filename} />
                      ) : (
                        <FileText size={18} className="text-[var(--pc-text-muted)]" />
                      )}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="text-xs font-semibold truncate">{m.filename}</div>
                      <div className="text-[11px] font-mono text-[var(--pc-text-muted)] truncate">
                        {m.suggested_path}
                      </div>
                      <div className="text-[11px] text-[var(--pc-text-muted)]">
                        {formatBytes(m.size_bytes)}
                        {m.width && m.height ? ` · ${m.width}×${m.height}` : ""}
                      </div>
                    </div>
                    <Button
                      variant="ghost"
                      size="icon"
                      title="Archive media"
                      onClick={() => void handleArchiveMedia(m.id)}
                    >
                      <Trash2 size={14} />
                    </Button>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </section>

      {/* Immutable Releases & 1-Click Rollback */}
      <section className="pc-card p-5 space-y-4">
        <div className="flex items-center justify-between">
          <div>
            <h2 className="text-base font-semibold flex items-center gap-2">
              <History size={16} /> Releases
            </h2>
            <p className="text-xs text-[var(--pc-text-muted)]">
              Every publish creates an immutable content-addressed snapshot with instant atomic rollback.
            </p>
          </div>
          <span className="text-xs font-mono text-[var(--pc-text-muted)]">
            {releases.length} total
          </span>
        </div>

        {releases.length === 0 ? (
          <div className="py-8 text-center text-xs text-[var(--pc-text-muted)]">
            No releases published yet. Ask your connected AI agent to publish your site.
          </div>
        ) : (
          <div className="divide-y divide-[var(--pc-border)] rounded-lg border border-[var(--pc-border)] overflow-hidden">
            {releases.map((rel) => {
              const isOpen = expandedRel === rel.id;
              const files = releaseFiles[rel.id];
              return (
                <div key={rel.id} className="bg-[var(--pc-surface)]">
                  <div className="p-3.5 flex flex-wrap items-center justify-between gap-3">
                    <button
                      type="button"
                      onClick={() => void handleToggleFiles(rel.id)}
                      className="flex items-center gap-2.5 text-left min-w-0 flex-1"
                    >
                      {isOpen ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
                      <span className="font-mono text-xs font-bold px-2 py-0.5 rounded bg-[var(--pc-surface-subtle)]">
                        v{rel.version}
                      </span>
                      {rel.active && workspace?.custom_domain && (
                        <span className="rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-semibold text-emerald-700 dark:text-emerald-300">
                          Live
                        </span>
                      )}
                      {rel.active && !workspace?.custom_domain && (
                        <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-semibold text-amber-800 dark:text-amber-300">
                          Ready · Domain required
                        </span>
                      )}
                      {rel.status === "draft" && (
                        <span className="rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-semibold text-amber-700 dark:text-amber-300">
                          Draft
                        </span>
                      )}
                      <div className="min-w-0">
                        <div className="text-sm font-medium truncate">
                          {rel.message || "Untitled release"}
                        </div>
                        <div className="text-[11px] text-[var(--pc-text-muted)]">
                          {rel.file_count} files · {formatBytes(rel.total_bytes)} ·{" "}
                          {rel.reported_agent || rel.actor} ·{" "}
                          {rel.created.slice(0, 16).replace("T", " ")}
                        </div>
                      </div>
                    </button>

                    {!rel.active && rel.file_count > 0 && (
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={rollingBack === rel.id}
                        onClick={() => void handleRollback(rel)}
                      >
                        <RotateCcw size={13} />
                        {rollingBack === rel.id ? "Rolling back..." : "Rollback"}
                      </Button>
                    )}
                  </div>

                  {isOpen && (
                    <div className="border-t border-[var(--pc-border)] bg-[var(--pc-surface-subtle)]/50 px-4 py-3">
                      {!files ? (
                        <div className="text-xs text-[var(--pc-text-muted)]">Loading files...</div>
                      ) : (
                        <div className="space-y-1">
                          {!workspace?.custom_domain && (
                            <div className="text-[11px] text-[var(--pc-text-muted)] pb-1.5 mb-1.5 border-b border-[var(--pc-border)]">
                              Preview your HTML locally with your agent before publishing, then
                              attach a custom domain on Drop to serve these files publicly.
                            </div>
                          )}
                          {files.map((f) => (
                            <div
                              key={f.id}
                              className="flex items-center justify-between gap-2 text-xs py-1"
                            >
                              <span className="flex items-center gap-2 font-mono truncate">
                                <FileCode2 size={13} className="text-[var(--pc-text-muted)] shrink-0" />
                                {f.path}
                              </span>
                              <span className="text-[11px] text-[var(--pc-text-muted)] font-mono shrink-0">
                                {f.content_type.split(";")[0]} · {formatBytes(f.size_bytes)}
                              </span>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Redirects */}
      <section className="pc-card p-5 space-y-4">
        <div>
          <h2 className="text-base font-semibold">Redirects</h2>
          <p className="text-xs text-[var(--pc-text-muted)]">
            Map short paths like <code className="font-mono">/cv</code> or{" "}
            <code className="font-mono">/old/*</code> to internal files or external URLs.
          </p>
        </div>

        <form
          onSubmit={(e) => void handleAddRedirect(e)}
          className="flex flex-wrap items-center gap-2"
        >
          <input
            value={srcPath}
            onChange={(e) => setSrcPath(e.target.value)}
            placeholder="/cv"
            className="pc-input text-xs font-mono w-36"
          />
          <ArrowRight size={14} className="text-[var(--pc-text-muted)]" />
          <input
            value={destPath}
            onChange={(e) => setDestPath(e.target.value)}
            placeholder="/assets/cv.pdf or https://..."
            className="pc-input text-xs font-mono flex-1 min-w-[180px]"
          />
          <select
            value={statusCode}
            onChange={(e) => setStatusCode(Number(e.target.value))}
            className="rounded-lg border border-[var(--pc-border-strong)] bg-[var(--pc-surface)] px-2.5 py-2 text-xs font-mono"
          >
            <option value={301}>301</option>
            <option value={302}>302</option>
          </select>
          <Button type="submit" variant="secondary" size="sm">
            <Plus size={14} /> Add
          </Button>
        </form>

        {redirects.length > 0 && (
          <div className="divide-y divide-[var(--pc-border)] rounded-lg border border-[var(--pc-border)]">
            {redirects.map((red) => (
              <div
                key={red.id}
                className="px-3.5 py-2.5 flex items-center justify-between gap-3 text-xs"
              >
                <div className="flex items-center gap-2 min-w-0 font-mono">
                  <span className="font-semibold">{red.source_path}</span>
                  <ArrowRight size={12} className="text-[var(--pc-text-muted)] shrink-0" />
                  <span className="truncate text-[var(--pc-text-muted)]">{red.destination}</span>
                  <span className="rounded bg-[var(--pc-surface-subtle)] px-1.5 py-0.5 text-[10px]">
                    {red.status_code}
                  </span>
                </div>
                <Button
                  variant="ghost"
                  size="icon"
                  title="Delete redirect"
                  onClick={() => void handleDeleteRedirect(red.id)}
                >
                  <Trash2 size={14} />
                </Button>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  );
}

function AuthThumb({ url, alt }: { url: string; alt: string }) {
  const [src, setSrc] = useState<string>("");
  useEffect(() => {
    let active = true;
    let objectUrl = "";
    fetch(url, { headers: { Authorization: pb.authStore.token } })
      .then((r) => (r.ok ? r.blob() : null))
      .then((blob) => {
        if (!active || !blob) return;
        objectUrl = URL.createObjectURL(blob);
        setSrc(objectUrl);
      })
      .catch(() => {});
    return () => {
      active = false;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [url]);
  if (!src) return <ImageIcon size={18} className="text-[var(--pc-text-muted)]" />;
  return <img src={src} alt={alt} className="h-full w-full object-cover" />;
}
