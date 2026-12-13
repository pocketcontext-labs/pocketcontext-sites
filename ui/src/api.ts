import PocketBase, {
  BaseAuthStore,
  LocalAuthStore,
  type RecordAuthResponse,
  type SendOptions,
} from "pocketbase";
import type {
  AnalyticsSummary,
  SiteFile,
  SiteForm,
  SiteMedia,
  SiteRedirect,
  SiteRelease,
  SiteSettings,
  SiteSubmission,
  WorkspaceInfo,
} from "./sites/types";

export const sessionKey = "pocketcontext.sites.reader.auth";
export const ACCOUNT_EMAIL = "account@local.invalid";

function browserAuthStore(): BaseAuthStore {
  try {
    const probe = `${sessionKey}.probe.${Math.random()}`;
    window.localStorage.setItem(probe, "1");
    window.localStorage.removeItem(probe);
    return new LocalAuthStore(sessionKey);
  } catch {
    return new BaseAuthStore();
  }
}

const authStore = browserAuthStore();
if (typeof window !== "undefined" && authStore instanceof LocalAuthStore) {
  window.addEventListener("storage", (event) => {
    if (event.storageArea !== window.localStorage) return;
    if (event.key === null || event.key === sessionKey) cancelLogin();
    if (event.key === null) authStore.clear();
  });
}
if (authStore.record?.collectionName !== "users" || !authStore.isValid) {
  authStore.clear();
}

export let sessionGeneration = 0;
function identityKey() {
  return authStore.token
    ? `${authStore.record?.collectionName}:${authStore.record?.id}`
    : "";
}
let activeIdentity = identityKey();
authStore.onChange(() => {
  const next = identityKey();
  if (next === activeIdentity) {
    if (next) {
      refreshedAt = Date.now();
      refreshedToken = authStore.token;
    }
    return;
  }
  activeIdentity = next;
  sessionGeneration++;
});

export const pb = new PocketBase(
  typeof window === "undefined" ? "http://localhost" : window.location.origin,
  authStore,
);
pb.autoCancellation(false);

const send = pb.send.bind(pb);
pb.send = async <T = unknown>(
  path: string,
  options: SendOptions = {},
): Promise<T> => {
  const generation = sessionGeneration;
  const token = authStore.token;
  const identity = identityKey();
  try {
    const result = await send<T>(path, options);
    if (generation !== sessionGeneration || identity !== identityKey()) {
      throw new Error("Session changed");
    }
    return result;
  } catch (error) {
    const status = (error as { status?: number }).status;
    if (
      generation === sessionGeneration &&
      token &&
      token === authStore.token &&
      (status === 401 || status === 403)
    ) {
      authStore.clear();
    }
    throw error;
  }
};

let pendingSignIn: { cancel: (message?: string) => void } | null = null;
async function signIn(
  exchange: (client: PocketBase) => Promise<RecordAuthResponse>,
): Promise<void> {
  pendingSignIn?.cancel();
  const generation = sessionGeneration;
  const token = authStore.token;
  const client = new PocketBase(pb.baseURL, new BaseAuthStore());
  client.autoCancellation(false);
  let ended = false;
  let rejectAttempt: (error: Error) => void = () => {};
  const attempt = {
    cancel(message = "Sign-in cancelled. You can try again.") {
      if (ended) return;
      ended = true;
      client.cancelAllRequests();
      rejectAttempt(Object.assign(new Error(message), { isAbort: true }));
    },
  };
  pendingSignIn = attempt;
  try {
    const result = await new Promise<RecordAuthResponse>((resolve, reject) => {
      rejectAttempt = reject;
      exchange(client).then(resolve, reject);
    });
    if (
      ended ||
      pendingSignIn !== attempt ||
      generation !== sessionGeneration ||
      token !== authStore.token
    ) {
      throw new Error("Session changed");
    }
    if (
      typeof result?.token !== "string" ||
      !result.token ||
      result.record?.collectionName !== "users"
    ) {
      throw new Error("Invalid account identity");
    }
    refreshedAt = Date.now();
    refreshedToken = result.token;
    authStore.save(result.token, result.record);
  } finally {
    ended = true;
    if (pendingSignIn === attempt) pendingSignIn = null;
  }
}

export function cancelLogin(): void {
  pendingSignIn?.cancel();
}

export type AuthMode = "email" | "email-code" | "password";

export async function loginMode(): Promise<{
  mode: AuthMode;
  identitySignIn: boolean;
}> {
  const client = new PocketBase(pb.baseURL, new BaseAuthStore());
  const result = await client.send<{
    mode: string;
    codeOnly?: boolean;
    identitySignIn?: boolean;
  }>("/api/bundle/auth-mode", { method: "GET" });
  if (result.mode !== "email" && result.mode !== "password") {
    throw new Error("Unable to load sign-in options.");
  }
  const mode: AuthMode =
    result.mode === "email" && result.codeOnly ? "email-code" : result.mode;
  return {
    mode,
    identitySignIn: result.mode === "email" && result.identitySignIn === true,
  };
}

export async function loginPassword(password: string): Promise<void> {
  await signIn((client) =>
    client.collection("users").authWithPassword(ACCOUNT_EMAIL, password),
  );
}

export function normalizeCode(input: string): string {
  let code = input.trim();
  const hash = code.indexOf("#");
  if (hash >= 0) code = code.slice(hash + 1);
  if (!/^[A-Za-z0-9_-]{8,256}$/.test(code)) {
    throw new Error("Enter the sign-in code exactly as it was given to you");
  }
  return code;
}

export async function loginCode(input: string): Promise<void> {
  const code = normalizeCode(input);
  await signIn((client) =>
    client.send<RecordAuthResponse>("/api/bundle/redeem", {
      method: "POST",
      body: { code },
    }),
  );
}

export async function requestEmailLogin(email: string): Promise<string> {
  const client = new PocketBase(pb.baseURL, new BaseAuthStore());
  const result = await client.collection("users").requestOTP(email.trim());
  return result.otpId;
}

export async function loginEmail(otpId: string, password: string): Promise<void> {
  await signIn((client) =>
    client.collection("users").authWithOTP(otpId, password),
  );
}

export async function loginEmailCode(otpId: string, code: string): Promise<void> {
  await signIn((client) =>
    client.send<RecordAuthResponse>("/api/collections/users/auth-with-otp-code", {
      method: "POST",
      body: { otpId, code },
    }),
  );
}

export async function loginWithDrop(code: string, state: string): Promise<void> {
  await signIn((client) =>
    client.send<RecordAuthResponse>("/api/drop/sign-in", {
      method: "POST",
      body: { code, state },
    }),
  );
}

let refreshedAt = 0;
let refreshedToken = "";
export async function refreshSession(): Promise<void> {
  const initiatingToken = pb.authStore.token;
  if (!initiatingToken) throw new Error("Please sign in to continue");
  const generation = sessionGeneration;
  if (initiatingToken === refreshedToken && Date.now() - refreshedAt < 300000) {
    return;
  }
  const result = await pb.send<RecordAuthResponse>(
    "/api/collections/users/auth-refresh",
    { method: "POST", headers: { Authorization: initiatingToken } },
  );
  if (
    pb.authStore.token !== initiatingToken ||
    generation !== sessionGeneration
  ) {
    return;
  }
  if (result.record.collectionName !== "users") {
    throw new Error("Invalid account identity");
  }
  refreshedAt = Date.now();
  refreshedToken = result.token;
  pb.authStore.save(result.token, result.record);
}

export function logout(): void {
  cancelLogin();
  pb.authStore.clear();
}

// --- PocketContext Sites API ---

export async function readOp<T = Record<string, unknown>>(
  op: string,
  input: Record<string, unknown> = {},
): Promise<T> {
  return pb.send<T>("/api/sites/read", {
    method: "POST",
    body: { op, input },
  });
}

export async function writeOp<T = Record<string, unknown>>(
  op: string,
  input: Record<string, unknown> = {},
): Promise<T> {
  return pb.send<T>("/api/sites/write", {
    method: "POST",
    body: { op, input },
  });
}

export async function readWorkspaceInfo(): Promise<WorkspaceInfo> {
  return readOp<WorkspaceInfo>("workspace.info");
}

export async function readReleases(limit = 50): Promise<{
  items: SiteRelease[];
  active_release_id: string;
}> {
  return readOp("release.list", { limit });
}

export async function readRelease(releaseId: string): Promise<{
  release: SiteRelease;
  files: SiteFile[];
}> {
  return readOp("release.get", { release_id: releaseId });
}

export async function rollbackRelease(releaseId: string): Promise<{
  ok: boolean;
  release: SiteRelease;
}> {
  return writeOp("release.rollback", { release_id: releaseId });
}

export async function readMedia(): Promise<{ items: SiteMedia[] }> {
  return readOp("media.list");
}

export async function uploadMedia(
  file: File,
  suggestedPath?: string,
  altText?: string,
): Promise<SiteMedia> {
  const formData = new FormData();
  formData.append("file", file);
  if (suggestedPath) formData.append("suggested_path", suggestedPath);
  if (altText) formData.append("alt_text", altText);
  return pb.send<SiteMedia>("/api/sites/media", {
    method: "POST",
    body: formData,
  });
}

export async function updateMedia(
  id: string,
  patch: { suggested_path?: string; alt_text?: string },
): Promise<SiteMedia> {
  return writeOp("media.update", { id, ...patch });
}

export async function archiveMedia(id: string): Promise<{ ok: boolean }> {
  return writeOp("media.archive", { id });
}

export async function readRedirects(): Promise<{ items: SiteRedirect[] }> {
  return readOp("redirects.list");
}

export async function upsertRedirect(input: {
  source_path: string;
  destination: string;
  status_code?: number;
  enabled?: boolean;
}): Promise<SiteRedirect> {
  return writeOp("redirect.upsert", input);
}

export async function deleteRedirect(id: string): Promise<{ ok: boolean }> {
  return writeOp("redirect.delete", { id });
}

export async function readAnalyticsSummary(params: {
  period?: "today" | "24h" | "7d" | "30d" | "all";
  path?: string;
  country?: string;
  referrer?: string;
} = {}): Promise<AnalyticsSummary> {
  return readOp("analytics.summary", params);
}

export async function readForms(): Promise<{ items: SiteForm[] }> {
  return readOp("forms.list");
}

export async function createForm(input: {
  slug: string;
  name?: string;
  success_redirect?: string;
}): Promise<SiteForm> {
  return writeOp("form.create", input);
}

export async function updateForm(
  input: Record<string, unknown>,
): Promise<SiteForm> {
  return writeOp("form.update", input);
}

export async function testFormAlert(slug: string): Promise<{ ok: boolean; sent: string[] }> {
  return writeOp("form.test_alert", { slug });
}

export async function readSubmissions(params: {
  form_slug?: string;
  status?: string;
  limit?: number;
  offset?: number;
} = {}): Promise<{ items: SiteSubmission[]; unread_count: number }> {
  return readOp("submissions.list", params);
}

export async function updateSubmissionStatus(
  id: string,
  status: "unread" | "read" | "archived" | "spam",
): Promise<SiteSubmission> {
  return writeOp("submission.update", { id, status });
}

export async function updateSettings(
  patch: Record<string, unknown>,
): Promise<SiteSettings> {
  return writeOp("settings.update", patch);
}

export async function updateMCPRedirectExceptions(
  exceptions: string[],
): Promise<SiteSettings> {
  return writeOp("settings.update", { mcp_redirect_exceptions: exceptions });
}

export async function downloadAuthenticated(
  path: string,
  filename: string,
): Promise<void> {
  const res = await fetch(path, {
    headers: { Authorization: pb.authStore.token },
  });
  if (!res.ok) {
    throw new Error(`Download failed (${res.status})`);
  }
  const blob = await res.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

export interface WorkspaceCopy {
  id: string;
  created_at: string;
  size_bytes: number;
  note?: string;
}

export type Connection = { kind: "mcp"; url: string } | { kind: "local" };
export type ConnectionState =
  | Connection
  | { kind: "checking" }
  | { kind: "unknown" };

export interface ConnectedApp {
  id: string;
  name: string;
  created: number;
}

async function oauthConnectionsRequest<T>(body?: { id: string }): Promise<T> {
  const response = await fetch("/oauth/connections", {
    method: body ? "POST" : "GET",
    credentials: "same-origin",
    redirect: "error",
    headers: {
      Authorization: `Bearer ${pb.authStore.token}`,
      Accept: "application/json",
      "Content-Type": "application/json",
    },
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!response.ok) {
    throw new Error("Connected apps are unavailable.");
  }
  return (await response.json()) as T;
}

export async function connection(): Promise<Connection> {
  const response = await fetch("/.well-known/oauth-protected-resource", {
    cache: "no-store",
    credentials: "same-origin",
  });
  if (response.status === 404) return { kind: "local" };
  if (!response.ok) throw new Error("Connection details unavailable.");
  const { resource } = (await response.json()) as { resource?: unknown };
  if (typeof resource !== "string") {
    throw new Error("Connection details unavailable.");
  }
  const url = new URL(resource);
  if (url.protocol !== "https:" || url.pathname !== "/mcp") {
    throw new Error("Connection details unavailable.");
  }
  return { kind: "mcp", url: resource };
}

export async function connectedApps(): Promise<ConnectedApp[]> {
  const { connections } = await oauthConnectionsRequest<{
    connections: ConnectedApp[];
  }>();
  return Array.isArray(connections) ? connections : [];
}

export async function revokeConnectedApp(id: string): Promise<void> {
  await oauthConnectionsRequest({ id });
}

export interface WakeStatus {
  mode: "direct" | "drop";
  configured: boolean;
  wake_path: string;
  wake_host?: string;
  subscribers_total: number;
  wildcard_subscribers: number;
  connected_topics: string[];
}

export interface WakeTokenResponse {
  token: string;
  wake_path: string;
  wake_host?: string;
  mode: "direct" | "drop";
  rotatable: boolean;
  topics?: string[];
  queue_id: string;
  seq: number;
  subscribers: number;
}

export interface WakeTestResponse {
  queue_id: string;
  seq: number;
  topic?: string;
  subscribers: number;
}

export async function wakeStatus(): Promise<WakeStatus> {
  return pb.send("/api/sites/wake-status", { method: "GET" });
}

export async function mintWakeToken(options?: {
  rotate?: boolean;
  topics?: string[];
}): Promise<WakeTokenResponse> {
  return pb.send("/api/sites/wake-token", {
    method: "POST",
    body: {
      rotate: Boolean(options?.rotate),
      topics: options?.topics ?? [],
    },
  });
}

export async function testWakeRing(topic?: string): Promise<WakeTestResponse> {
  return pb.send("/api/sites/wake-test", {
    method: "POST",
    body: topic ? { topic } : {},
  });
}

export interface WakeWebhookStatus {
  enabled: boolean;
  url_configured: boolean;
  receiver_host?: string;
  secret_configured: boolean;
  topics: string[];
  last_status?: number;
  last_error?: string;
  last_delivery_at?: string;
  last_test_ok: boolean;
  last_test_at?: string;
}

export interface WakeWebhookTestResponse {
  ok: boolean;
  status_code?: number;
  error?: string;
  tested_at: string;
}

export async function wakeWebhookStatus(): Promise<WakeWebhookStatus> {
  return pb.send("/api/sites/wake-webhook", { method: "GET" });
}

export async function updateWakeWebhook(input: {
  enabled?: boolean;
  url?: string;
  secret?: string;
  topics?: string[];
  clear?: boolean;
}): Promise<WakeWebhookStatus> {
  return pb.send("/api/sites/wake-webhook", {
    method: "POST",
    body: input,
  });
}

export async function testWakeWebhook(topic?: string): Promise<WakeWebhookTestResponse> {
  return pb.send("/api/sites/wake-webhook-test", {
    method: "POST",
    body: topic ? { topic } : {},
  });
}

export async function listWorkspaceCopies(): Promise<{ copies: WorkspaceCopy[] } | null> {
  try {
    return await pb.send("/api/workspace/copies", { method: "GET" });
  } catch {
    return null;
  }
}

export async function createWorkspaceCopy(note?: string): Promise<unknown> {
  return pb.send("/api/workspace/copies", {
    method: "POST",
    body: note ? { note } : {},
  });
}

export async function restoreWorkspaceCopy(id: string): Promise<unknown> {
  return pb.send("/api/workspace/copies/restore", {
    method: "POST",
    body: { id },
  });
}

export const api = {
  cancelLogin,
  loginMode,
  loginPassword,
  loginCode,
  requestEmailLogin,
  loginEmail,
  loginEmailCode,
  loginWithDrop,
  refreshSession,
  logout,
  readOp,
  writeOp,
  readWorkspaceInfo,
  readReleases,
  readRelease,
  rollbackRelease,
  readMedia,
  uploadMedia,
  updateMedia,
  archiveMedia,
  readRedirects,
  upsertRedirect,
  deleteRedirect,
  readAnalyticsSummary,
  readForms,
  createForm,
  updateForm,
  testFormAlert,
  readSubmissions,
  updateSubmissionStatus,
  updateSettings,
  updateMCPRedirectExceptions,
  downloadAuthenticated,
  connection,
  connectedApps,
  revokeConnectedApp,
  wakeStatus,
  mintWakeToken,
  testWakeRing,
  wakeWebhookStatus,
  updateWakeWebhook,
  testWakeWebhook,
  listWorkspaceCopies,
  createWorkspaceCopy,
  restoreWorkspaceCopy,
};
