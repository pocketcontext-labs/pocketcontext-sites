import { StrictMode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import SignIn from "./SignIn";
import { api } from "./api";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  window.history.replaceState(null, "", "/");
});

describe("SignIn Drop SSO fragment callback", () => {
  it("redeems #code and #state from URL fragment without flashing the login form", async () => {
    window.history.replaceState(null, "", "/#code=drop-code-123&state=drop-state-456");
    vi.spyOn(api, "loginMode").mockResolvedValue({
      mode: "email-code",
      identitySignIn: true,
    });
    let finishDrop!: () => void;
    const dropSpy = vi.spyOn(api, "loginWithDrop").mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          finishDrop = resolve;
        }),
    );

    render(
      <StrictMode>
        <SignIn />
      </StrictMode>,
    );

    expect(screen.getByRole("status")).toHaveTextContent("Signing in with Drop…");
    expect(screen.queryByRole("link", { name: /Sign in with Drop/ })).toBeNull();
    expect(screen.queryByLabelText("Owner email")).toBeNull();

    await waitFor(() => {
      expect(dropSpy).toHaveBeenCalledTimes(1);
      expect(dropSpy).toHaveBeenCalledWith("drop-code-123", "drop-state-456");
    });
    expect(window.location.hash).toBe("");
    expect(screen.getByRole("status")).toHaveTextContent("Signing in with Drop…");
    expect(screen.queryByLabelText("Owner email")).toBeNull();

    finishDrop();
    await Promise.resolve();
    expect(screen.queryByLabelText("Owner email")).toBeNull();
  });

  it("falls back to the login form with an error when Drop sign-in fails", async () => {
    window.history.replaceState(null, "", "/#code=drop-code-123&state=drop-state-456");
    vi.spyOn(api, "loginMode").mockResolvedValue({
      mode: "email-code",
      identitySignIn: true,
    });
    vi.spyOn(api, "loginWithDrop").mockRejectedValue(new Error("unavailable"));

    render(<SignIn />);

    expect(await screen.findByRole("alert")).toHaveTextContent(/Could not sign in with Drop/);
    expect(screen.getByLabelText("Owner email")).toBeInTheDocument();
  });

  it("shows the normal login form when Drop sign-in is disabled", async () => {
    window.history.replaceState(null, "", "/#code=drop-code-123&state=drop-state-456");
    vi.spyOn(api, "loginMode").mockResolvedValue({
      mode: "email-code",
      identitySignIn: false,
    });
    const dropSpy = vi.spyOn(api, "loginWithDrop").mockResolvedValue();

    render(<SignIn />);

    expect(await screen.findByLabelText("Owner email")).toBeInTheDocument();
    expect(dropSpy).not.toHaveBeenCalled();
  });
});
