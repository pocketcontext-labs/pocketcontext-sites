import { useEffect, useRef, useState, type FormEvent } from "react";
import { api, type AuthMode } from "./api";
import Brand from "./Brand";
import { message } from "./errors";
import { Button } from "./components/ui/primitives";
import {
  clearLoginReturn,
  isDropCallbackHash,
  rememberDropReturn,
  rememberLoginReturn,
  takeDropReturn,
  takeLoginReturn,
} from "./oauthReturn";

function readDropCallback(): { code: string; state: string } | null {
  if (typeof window === "undefined") return null;
  if (isDropCallbackHash(window.location.hash)) {
    const hashParams = new URLSearchParams(window.location.hash.slice(1));
    const code = hashParams.get("code");
    const state = hashParams.get("state");
    if (code && state) return { code, state };
  }
  const searchParams = new URLSearchParams(window.location.search);
  const code = searchParams.get("code");
  const state = searchParams.get("state");
  if (code && state) return { code, state };
  return null;
}

export default function SignIn({
  oauthReturn = false,
  onHashRestored,
}: {
  oauthReturn?: boolean;
  onHashRestored?: (hash: string) => void;
} = {}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [authMode, setAuthMode] = useState<AuthMode | null>(null);
  const [dropSignIn, setDropSignIn] = useState(false);
  const [completingDrop, setCompletingDrop] = useState(() =>
    Boolean(readDropCallback()),
  );
  const [localTab, setLocalTab] = useState<"password" | "code">("password");
  const [email, setEmail] = useState("");
  const [otpId, setOtpId] = useState("");
  const [emailCode, setEmailCode] = useState("");
  const completedDropReturn = useRef(false);
  const completedEmailLink = useRef(false);

  useEffect(() => {
    let active = true;
    api
      .loginMode()
      .then((res) => {
        if (!active) return;
        setAuthMode(res.mode);
        setDropSignIn(res.identitySignIn);
        if (!res.identitySignIn) setCompletingDrop(false);
      })
      .catch(() => {
        if (active) {
          setCompletingDrop(false);
          setAuthMode("password");
        }
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (!dropSignIn || completedDropReturn.current) return;
    const callback = readDropCallback();
    if (!callback) {
      setCompletingDrop(false);
      return;
    }
    completedDropReturn.current = true;
    setCompletingDrop(true);
    const restoredHash = takeDropReturn();
    window.history.replaceState(
      null,
      "",
      window.location.pathname + window.location.search + restoredHash,
    );
    if (restoredHash) onHashRestored?.(restoredHash);
    setBusy(true);
    setError("");
    void api
      .loginWithDrop(callback.code, callback.state)
      .catch(() => {
        setCompletingDrop(false);
        setError("Could not sign in with Drop. Try again or use the email code.");
        setBusy(false);
      });
  }, [dropSignIn, onHashRestored]);

  useEffect(() => {
    if (completedEmailLink.current) return;
    const hash = window.location.hash;
    if (!hash.startsWith("#/login?")) return;
    const hp = new URLSearchParams(hash.slice("#/login?".length));
    const hOtp = hp.get("otpId");
    const hTok = hp.get("otp") || hp.get("token") || hp.get("password");
    if (!hOtp || !hTok) return;
    completedEmailLink.current = true;
    const savedReturn = takeLoginReturn() || "";
    window.history.replaceState(
      null,
      "",
      window.location.pathname + window.location.search + savedReturn,
    );
    if (savedReturn) onHashRestored?.(savedReturn);
    setBusy(true);
    setError("");
    void api
      .loginEmail(hOtp, hTok)
      .catch((e) => {
        setError(message(e));
      })
      .finally(() => {
        setBusy(false);
      });
  }, [onHashRestored]);

  const attempt = async (action: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  };

  const submitLocal = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    void attempt(() =>
      localTab === "password"
        ? api.loginPassword(String(form.get("password")))
        : api.loginCode(String(form.get("code"))),
    );
  };

  const submitEmailRequest = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void attempt(async () => {
      rememberLoginReturn(window.location.hash);
      const id = await api.requestEmailLogin(email);
      setOtpId(id);
    });
  };

  const submitEmailCode = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void attempt(async () => {
      await api.loginEmailCode(otpId, emailCode.trim());
      clearLoginReturn();
    });
  };

  if (completingDrop) {
    return (
      <main className="min-h-dvh grid place-items-center p-6 bg-[var(--pc-bg)]">
        <section
          className="pc-card w-full max-w-[410px] p-7 space-y-5"
          aria-labelledby="sign-in-title"
        >
          <Brand />
          <h1 id="sign-in-title" className="sr-only">
            Sign in
          </h1>
          <p role="status" className="text-sm text-[var(--pc-text-muted)]">
            Signing in with Drop…
          </p>
        </section>
      </main>
    );
  }

  return (
    <main className="min-h-dvh grid place-items-center p-6 bg-[var(--pc-bg)]">
      <section
        className="pc-card w-full max-w-[410px] p-7 space-y-5"
        aria-labelledby="sign-in-title"
      >
        <Brand />
        <div>
          <h1 id="sign-in-title" className="text-2xl font-semibold tracking-tight">
            Sign in
          </h1>
          <p className="text-sm text-[var(--pc-text-muted)] mt-1">
            {oauthReturn
              ? "Sign in with your owner account to approve the MCP connection."
              : "Access your PocketContext Sites workspace."}
          </p>
        </div>

        {authMode === null && (
          <p className="text-sm text-[var(--pc-text-muted)]">Checking sign-in options…</p>
        )}

        {authMode === "password" && (
          <>
            <form className="space-y-4" onSubmit={submitLocal} key={localTab}>
              {localTab === "password" ? (
                <label className="block space-y-1.5 text-sm font-medium">
                  <span>Password</span>
                  <input
                    required
                    name="password"
                    type="password"
                    autoComplete="current-password"
                    className="pc-input"
                  />
                </label>
              ) : (
                <label className="block space-y-1.5 text-sm font-medium">
                  <span>Sign-in code</span>
                  <input
                    required
                    name="code"
                    autoComplete="one-time-code"
                    spellCheck={false}
                    autoCapitalize="off"
                    className="pc-input"
                  />
                </label>
              )}
              <Button variant="primary" type="submit" disabled={busy} className="w-full">
                Sign in
              </Button>
            </form>
            <div className="flex items-center justify-between text-xs text-[var(--pc-text-muted)]">
              <button
                type="button"
                className="underline hover:text-[var(--pc-text)] cursor-pointer bg-transparent border-0 p-0"
                onClick={() => {
                  api.cancelLogin();
                  setError("");
                  setLocalTab(localTab === "password" ? "code" : "password");
                }}
              >
                {localTab === "password"
                  ? "Use a sign-in code instead"
                  : "Use a password instead"}
              </button>
              <code>pocketcontext-sites open</code>
            </div>
          </>
        )}

        {(authMode === "email" || authMode === "email-code") && (
          <div className="space-y-4">
            {dropSignIn && (
              <div className="space-y-2">
                <a
                  href="/api/drop/sign-in"
                  onClick={() => rememberDropReturn(window.location.hash)}
                  className="pc-btn pc-btn--primary w-full"
                >
                  {busy ? "Signing in with Drop…" : "Sign in with Drop"}
                </a>
                <p className="text-xs text-center text-[var(--pc-text-muted)]">
                  or request a one-time email code
                </p>
              </div>
            )}

            {!otpId ? (
              <form className="space-y-3" onSubmit={submitEmailRequest}>
                <label className="block space-y-1.5 text-sm font-medium">
                  <span>Owner email</span>
                  <input
                    required
                    type="email"
                    autoComplete="email"
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    placeholder="you@example.com"
                    className="pc-input"
                  />
                </label>
                <Button
                  variant={dropSignIn ? "secondary" : "primary"}
                  type="submit"
                  disabled={busy}
                  className="w-full"
                >
                  Send sign-in code
                </Button>
              </form>
            ) : (
              <form className="space-y-3" onSubmit={submitEmailCode}>
                <p className="text-xs text-[var(--pc-text-muted)]">
                  Enter the 6-digit code sent to <strong>{email}</strong>.
                </p>
                <label className="block space-y-1.5 text-sm font-medium">
                  <span>6-digit code</span>
                  <input
                    required
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    maxLength={6}
                    value={emailCode}
                    onChange={(e) => setEmailCode(e.target.value)}
                    placeholder="123456"
                    className="pc-input text-center tracking-[0.25em] font-mono text-base"
                  />
                </label>
                <Button variant="primary" type="submit" disabled={busy} className="w-full">
                  Verify code
                </Button>
                <button
                  type="button"
                  onClick={() => {
                    setOtpId("");
                    setEmailCode("");
                  }}
                  className="text-xs underline text-[var(--pc-text-muted)] bg-transparent border-0 p-0 cursor-pointer"
                >
                  Use another email
                </button>
              </form>
            )}
          </div>
        )}

        {error && (
          <p
            role="alert"
            className="text-sm rounded-lg px-3 py-2 bg-[var(--pc-danger-soft)] text-[var(--pc-danger)]"
          >
            {error}
          </p>
        )}
      </section>
    </main>
  );
}
