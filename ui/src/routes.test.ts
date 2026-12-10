import { describe, expect, it } from "vitest";
import { parseRoute, routeToHash } from "./routes";
import { formatBytes } from "./sites/types";

describe("routes & sites helpers", () => {
  it("parses and serializes studio routes", () => {
    expect(parseRoute("")).toBe("overview");
    expect(parseRoute("#/")).toBe("overview");
    expect(parseRoute("#/inbox")).toBe("inbox");
    expect(parseRoute("#/site")).toBe("site");
    expect(parseRoute("#/releases")).toBe("site");
    expect(parseRoute("#/connect")).toBe("connect");
    expect(routeToHash("overview")).toBe("#/");
    expect(routeToHash("inbox")).toBe("#/inbox");
    expect(routeToHash("site")).toBe("#/site");
    expect(routeToHash("connect")).toBe("#/connect");
  });

  it("formats byte sizes cleanly", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(formatBytes(2 * 1024 * 1024)).toBe("2.0 MB");
  });
});
