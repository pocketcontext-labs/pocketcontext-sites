#!/usr/bin/env node
import { spawn as spawnProcess } from "node:child_process";
import { watch as fsWatch } from "node:fs";
import {
  access as accessPath,
  readdir,
  readFile,
  rename,
  rm,
  stat,
} from "node:fs/promises";
import { createServer, isIP } from "node:net";
import { dirname, join, relative, resolve } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath, pathToFileURL } from "node:url";
import { setTimeout as delay } from "node:timers/promises";

const root = fileURLToPath(new URL("../", import.meta.url));
export const DEFAULT_PORT = 8106;
const usage =
  "Usage: node scripts/dev.mjs --db PATH [--binary PATH] [--vite-port 5173] [--tunnel] [--watch-go] [--public-domain HOST [--dev-http-address 127.0.0.1:18098]]";
const valued = [
  "--db",
  "--binary",
  "--vite-port",
  "--public-domain",
  "--dev-http-address",
];

function validDomain(value) {
  if (
    value.length > 253 ||
    !value.includes(".") ||
    isIP(value) ||
    !value
      .split(".")
      .every((part) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(part))
  ) {
    throw new Error(
      "Public domain must be a lowercase DNS hostname without scheme, port or path",
    );
  }
  return value;
}

function validDevAddress(value) {
  const match = /^127\.0\.0\.1:([0-9]+)$/.exec(value);
  if (!match)
    throw new Error("Development HTTP address must be 127.0.0.1:PORT");
  validPort(Number(match[1]));
  return value;
}

export function parseOptions(args) {
  const options = {
    binary: join(
      root,
      "bin",
      process.platform === "win32"
        ? "pocketcontext-sites.exe"
        : "pocketcontext-sites",
    ),
    vitePort: 5175,
    tunnel: false,
    watchGo: false,
  };
  for (let i = 0; i < args.length; i++) {
    const name = args[i];
    if (name === "--tunnel") {
      if (options.tunnel) throw new Error(usage);
      options.tunnel = true;
      continue;
    }
    if (name === "--watch-go") {
      if (options.watchGo) throw new Error(usage);
      options.watchGo = true;
      continue;
    }
    if (
      !valued.includes(name) ||
      !args[i + 1] ||
      args[i + 1].startsWith("--")
    ) {
      throw new Error(usage);
    }
    const value = args[++i];
    if (name === "--vite-port") options.vitePort = validPort(Number(value));
    else if (name === "--public-domain")
      options.publicDomain = validDomain(value);
    else if (name === "--dev-http-address")
      options.devHTTPAddress = validDevAddress(value);
    else options[name.slice(2)] = resolve(value);
  }
  if (!options.db)
    throw new Error(`An explicit development database is required. ${usage}`);
  if (options.devHTTPAddress && !options.publicDomain)
    throw new Error("--dev-http-address requires --public-domain");
  if (options.tunnel && options.publicDomain)
    throw new Error("--tunnel cannot be combined with --public-domain");
  if (options.publicDomain) options.devHTTPAddress ||= "127.0.0.1:18106";
  return options;
}

function validPort(value) {
  if (!Number.isInteger(value) || value < 1024 || value > 65535)
    throw new Error("Port must be 1024-65535");
  return value;
}

export function launchConfiguration(options, inherited = process.env) {
  const upstream = `http://127.0.0.1:${options.vitePort}`;
  const origin = options.publicDomain
    ? `https://${options.publicDomain}`
    : `http://127.0.0.1:${options.port}`;
  const args = ["serve", "--db", options.db, "--ui-dev", upstream];
  // In public hosted mode, keep hosted SMTP/runtime bindings out of Vite's env.
  const viteEnv = options.publicDomain
    ? Object.fromEntries(
        Object.entries(inherited).filter(
          ([key]) => !key.startsWith("POCKETCONTEXT_SITES_"),
        ),
      )
    : { ...inherited };
  viteEnv.POCKETCONTEXT_SITES_DEV_PORT = String(options.port);
  if (options.publicDomain) {
    args.push(
      "--headless",
      "--hosted",
      "--domain",
      options.publicDomain,
      "--mcp",
      "--public-ui-dev",
      "--dev-http-address",
      options.devHTTPAddress,
    );
    viteEnv.POCKETCONTEXT_SITES_DEV_PUBLIC_DOMAIN = options.publicDomain;
  }
  return { args, viteEnv, upstream, origin };
}

export function shouldRebuildGoFile(relPath) {
  const normalized = relPath.replace(/\\/g, "/").replace(/^\.\//, "");
  if (
    normalized === "go.mod" ||
    normalized === "go.sum" ||
    normalized === "build-tags.txt" ||
    normalized === "server.json" ||
    (normalized.endsWith(".go") && !normalized.includes("/") && !normalized.endsWith("_test.go"))
  ) {
    return true;
  }
  if (
    (normalized.startsWith("cmd/") || normalized.startsWith("internal/")) &&
    normalized.endsWith(".go") &&
    !normalized.endsWith("_test.go")
  ) {
    return true;
  }
  return false;
}

async function listWatchDirs(baseDir) {
  const dirs = [baseDir];
  for (const sub of ["cmd", "internal"]) {
    const startDir = join(baseDir, sub);
    try {
      const queue = [startDir];
      while (queue.length > 0) {
        const current = queue.pop();
        dirs.push(current);
        const entries = await readdir(current, { withFileTypes: true });
        for (const entry of entries) {
          if (entry.isDirectory() && !entry.name.startsWith(".")) {
            queue.push(join(current, entry.name));
          }
        }
      }
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
  }
  return dirs;
}

export async function watchGoSources(baseDir, onChange) {
  const dirs = await listWatchDirs(baseDir);
  const watchers = [];
  let timer = null;
  for (const dir of dirs) {
    const watcher = fsWatch(dir, (_eventType, filename) => {
      if (!filename) return;
      const rel = relative(baseDir, join(dir, String(filename)));
      if (!shouldRebuildGoFile(rel)) return;
      if (timer) clearTimeout(timer);
      timer = setTimeout(() => {
        timer = null;
        onChange(rel);
      }, 250);
    });
    watchers.push(watcher);
  }
  return () => {
    if (timer) clearTimeout(timer);
    for (const watcher of watchers) watcher.close();
  };
}

export async function projectOptions(options) {
  const info = await stat(options.db).catch((error) => {
    if (error.code === "ENOENT")
      throw new Error(
        "Initialize an explicit development database with pocketcontext-sites init --db PATH first.",
      );
    throw error;
  });
  const db = info.isDirectory() ? join(options.db, "sites.db") : options.db;
  await accessPath(db);
  let config = {};
  try {
    config = JSON.parse(
      await readFile(join(dirname(db), "pocketcontext-sites.json"), "utf8"),
    );
  } catch (error) {
    if (error.code !== "ENOENT") throw error;
  }
  const port = validPort(
    config.port === undefined || config.port === 0 ? DEFAULT_PORT : config.port,
  );
  const listenPort = options.publicDomain
    ? Number(options.devHTTPAddress.split(":")[1])
    : port;
  if (listenPort === options.vitePort)
    throw new Error("PocketContext Sites and Vite must use different ports");
  return { ...options, db, port, listenPort };
}

export async function assertPortAvailable(port) {
  await new Promise((resolvePromise, reject) => {
    const server = createServer();
    server.once("error", () =>
      reject(
        new Error(
          `Port ${port} is already in use. Stop its server explicitly or choose another port.`,
        ),
      ),
    );
    server.listen(port, "127.0.0.1", () => server.close(resolvePromise));
  });
}

/**
 * Instructions for the person on the other computer. The address is printed
 * here, on this terminal only; it is never written to a log or file.
 */
export function tunnelInstructions({ address, port, code, expires }) {
  const url = `http://127.0.0.1:${port}`;
  const lines = [
    "",
    "Tunnel ready. Keep this address private: anyone with it can reach this port (sign-in is still required).",
    "",
    `  Tunnel address: ${address}`,
    "",
    "On the other computer, store the address without putting it in shell history (run `read -r ADDRESS` and paste it), then run:",
    "",
    `  printf '%s\\n' "$ADDRESS" | pocketcontext-sites tunnel forward --address-stdin --url ${url}`,
    "",
    `The forward must use the same port, ${port}. The server accepts only the Host 127.0.0.1:${port} or localhost:${port}, and the development security policy pins the hot-reload WebSocket to ws://127.0.0.1:${port}; a forward on any other port is refused.`,
  ];
  if (code) {
    lines.push(
      "",
      `Sign-in code (single use${expires ? `, expires ${expires}` : ""}):`,
      "",
      `  ${code}`,
      "",
      `With the forward running, open ${url}/bundle/login#${code} there, or choose "Use a sign-in code instead" at ${url} and paste the code.`,
      "For a new code run: pocketcontext-sites login-code --db PATH",
    );
  }
  lines.push("");
  return lines.join("\n");
}

/** Resolve with the first JSON line from tunnel serve that carries an address. */
export function firstTunnelAddress(stream, onLine = () => {}) {
  return new Promise((resolvePromise, reject) => {
    const lines = createInterface({ input: stream });
    let found = false;
    lines.on("line", (line) => {
      let data;
      try {
        data = JSON.parse(line);
      } catch {
        return;
      }
      if (typeof data?.address !== "string" || !data.address) return;
      onLine(data);
      if (!found) {
        found = true;
        resolvePromise(data);
      }
    });
    lines.once("close", () => {
      if (!found) reject(new Error("tunnel serve stopped without an address"));
    });
  });
}

function starter(spawn) {
  return function start(command, args, options = {}) {
    const child = spawn(command, args, { stdio: "inherit", ...options });
    const state = { child, done: false };
    state.exited = new Promise((resolvePromise) => {
      child.once("error", (error) => {
        state.done = true;
        resolvePromise(error.message);
      });
      child.once("exit", (code, signal) => {
        state.done = true;
        resolvePromise(signal || `exit ${code}`);
      });
    });
    return state;
  };
}

async function waitReady(fetch, url, state, signal, check) {
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    signal.throwIfAborted();
    if (state.done)
      throw new Error(
        `Process stopped before readiness: ${await state.exited}`,
      );
    try {
      const response = await fetch(url, {
        signal: AbortSignal.any([signal, AbortSignal.timeout(1000)]),
      });
      const ready = response.ok && (await check(response));
      if (!response.bodyUsed) await response.body?.cancel();
      if (ready && !state.done) return;
    } catch (error) {
      if (signal.aborted) throw error;
    }
    await delay(150, undefined, { signal });
  }
  throw new Error(`Server did not become ready within 60 seconds: ${url}`);
}

async function terminate(state, timeout = 5000) {
  if (!state || state.done) return;
  state.child.kill("SIGTERM");
  await Promise.race([state.exited, delay(timeout, undefined, { ref: false })]);
  if (!state.done) {
    state.child.kill("SIGKILL");
    await state.exited;
  }
}

async function collect(state) {
  let output = "";
  state.child.stdout.setEncoding("utf8");
  state.child.stdout.on("data", (chunk) => {
    output += chunk;
  });
  const result = await state.exited;
  if (result !== "exit 0") throw new Error(result);
  return output;
}

async function defaultRebuildGo(options, deps) {
  const tags = (await readFile(join(root, "build-tags.txt"), "utf8")).trim();
  const nextBinary = `${options.binary}.dev-next`;
  const start = starter(deps.spawn);
  const build = start(
    "go",
    ["build", "-trimpath", "-tags", tags, "-o", nextBinary, "./cmd/pocketcontext-sites"],
    { cwd: root, env: { ...process.env, CGO_ENABLED: "1" } },
  );
  const result = await build.exited;
  if (result !== "exit 0") {
    await rm(nextBinary, { force: true }).catch(() => {});
    return { ok: false, reason: result };
  }
  return { ok: true, nextBinary };
}

async function replaceBinary(nextBinary, targetBinary) {
  try {
    await rename(nextBinary, targetBinary);
  } catch (error) {
    if (process.platform === "win32") {
      await rm(targetBinary, { force: true });
      await rename(nextBinary, targetBinary);
      return;
    }
    throw error;
  }
}

const defaults = {
  spawn: spawnProcess,
  fetch: (...args) => globalThis.fetch(...args),
  access: accessPath,
  assertPortAvailable,
  log: (text) => console.log(text),
  signals: process,
  tunnelTimeout: 90_000,
  watchGo: watchGoSources,
  rebuildGo: defaultRebuildGo,
  replaceBinary,
};

export async function run(args, overrides = {}) {
  const deps = { ...defaults, ...overrides };
  const start = starter(deps.spawn);
  const options = await projectOptions(parseOptions(args));
  const launch = launchConfiguration(options, process.env);
  const vite = join(root, "ui", "node_modules", "vite", "bin", "vite.js");
  await deps.access(options.binary).catch(() => {
    throw new Error(
      `Build PocketContext Sites once with make build; executable missing: ${options.binary}`,
    );
  });
  await deps.access(vite).catch(() => {
    throw new Error(
      "Install frontend dependencies first: (cd ui && pnpm install --frozen-lockfile)",
    );
  });
  await deps.assertPortAvailable(options.listenPort);
  await deps.assertPortAvailable(options.vitePort);
  const controller = new AbortController();
  let finish;
  const interrupted = new Promise((resolvePromise) => {
    finish = resolvePromise;
  });
  const onSignal = () => {
    controller.abort();
    finish();
  };
  deps.signals.on("SIGINT", onSignal);
  deps.signals.on("SIGTERM", onSignal);
  let frontend;
  let backend;
  let tunnel;
  let stopGoWatch;
  let backendReady = false;
  let restartingBackend = false;

  async function stopBackendGracefully() {
    if (!backend || backend.done) return;
    if (backendReady) {
      // The authenticated stop endpoint flushes snapshots on Windows as well as Unix.
      const stop = start(options.binary, ["stop", "--db", options.db], {
        stdio: "ignore",
      });
      await Promise.race([
        stop.exited,
        delay(35_000, undefined, { ref: false }),
      ]);
      await terminate(stop);
      await Promise.race([
        backend.exited,
        delay(5000, undefined, { ref: false }),
      ]);
    }
    await terminate(backend, 35_000);
    backendReady = false;
  }

  async function startBackendAndWait() {
    backend = start(options.binary, launch.args, { cwd: root });
    if (options.publicDomain) {
      await waitReady(
        deps.fetch,
        `http://${options.devHTTPAddress}/up`,
        backend,
        controller.signal,
        async () => true,
      );
    } else {
      await waitReady(
        deps.fetch,
        `${launch.origin}/api/bundle/instance`,
        backend,
        controller.signal,
        async (response) => {
          const instance = await response.json();
          const config = JSON.parse(
            await readFile(
              join(dirname(options.db), "pocketcontext-sites.json"),
              "utf8",
            ),
          );
          return (
            instance.app === "pocketcontext-sites" &&
            instance.instance === config.instance &&
            instance.pid === backend.child.pid &&
            instance.uiDev === launch.upstream
          );
        },
      );
    }
    backendReady = true;
    return backend;
  }

  try {
    frontend = start(
      process.execPath,
      [vite, "--port", String(options.vitePort)],
      {
        cwd: join(root, "ui"),
        env: launch.viteEnv,
      },
    );
    await waitReady(
      deps.fetch,
      launch.upstream,
      frontend,
      controller.signal,
      async () => true,
    );
    await startBackendAndWait();
    deps.log(
      options.publicDomain
        ? `\nPublic development server ready at http://${options.devHTTPAddress} for ${launch.origin} (MCP ${launch.origin}/mcp, Vite ${launch.upstream}).`
        : `\nReader ready at ${launch.origin}. Sign in there, or run pocketcontext-sites open --db PATH in another terminal.`,
    );

    let failStopped;
    const unexpectedStop = new Promise((resolvePromise) => {
      failStopped = resolvePromise;
    });
    function watchBackendExit(current) {
      current.exited.then((value) => {
        if (!restartingBackend && !controller.signal.aborted && backend === current) {
          failStopped(`PocketContext Sites stopped (${value})`);
        }
      });
    }
    watchBackendExit(backend);

    const stopped = [
      interrupted,
      frontend.exited.then((value) => `Vite stopped (${value})`),
      unexpectedStop,
    ];

    if (options.watchGo) {
      let building = false;
      let pending = false;
      const runRebuild = async (changedPath) => {
        if (controller.signal.aborted) return;
        if (building) {
          pending = true;
          return;
        }
        building = true;
        try {
          deps.log(`\nGo file changed (${changedPath}); rebuilding backend...`);
          const built = await deps.rebuildGo(options, deps);
          if (controller.signal.aborted) return;
          if (!built.ok) {
            deps.log(
              `Go rebuild failed (${built.reason}); keeping previous backend running.`,
            );
            return;
          }
          restartingBackend = true;
          try {
            await stopBackendGracefully();
            if (controller.signal.aborted) return;
            await deps.replaceBinary(built.nextBinary, options.binary);
            const next = await startBackendAndWait();
            watchBackendExit(next);
            deps.log(`Backend restarted at ${launch.origin}.`);
          } finally {
            restartingBackend = false;
          }
        } catch (error) {
          if (!controller.signal.aborted) {
            deps.log(`Go rebuild error: ${error.message}`);
          }
        } finally {
          building = false;
          if (pending && !controller.signal.aborted) {
            pending = false;
            void runRebuild("queued changes");
          }
        }
      };
      stopGoWatch = await deps.watchGo(root, (rel) => {
        void runRebuild(rel);
      });
    }

    if (options.tunnel) {
      // stdout carries the address: read it here, print it once to this
      // terminal and nowhere else. stderr stays on the terminal.
      tunnel = start(options.binary, ["tunnel", "serve", "--db", options.db], {
        cwd: root,
        stdio: ["ignore", "pipe", "inherit"],
      });
      stopped.push(tunnel.exited.then((value) => `Tunnel stopped (${value})`));
      let printed = "";
      const ready = firstTunnelAddress(tunnel.child.stdout, (data) => {
        if (printed && data.address !== printed) {
          printed = data.address;
          deps.log(
            `\nThe tunnel address changed. New address: ${data.address}\n`,
          );
        }
      }).catch(() => new Promise(() => {})); // The exit below reports its status.
      const failed = Promise.race([
        tunnel.exited.then(
          (value) => `Tunnel stopped before it reported an address (${value})`,
        ),
        delay(deps.tunnelTimeout, undefined, {
          ref: false,
          signal: controller.signal,
        }).then(
          () =>
            `The tunnel did not report an address within ${deps.tunnelTimeout / 1000} seconds; check the network`,
        ),
      ]).then((reason) => {
        throw new Error(reason);
      });
      const served = await Promise.race([ready, failed, interrupted]);
      if (controller.signal.aborted || !served) return;
      printed = served.address;
      let code;
      try {
        const issued = start(
          options.binary,
          ["login-code", "--db", options.db],
          { cwd: root, stdio: ["ignore", "pipe", "inherit"] },
        );
        code = JSON.parse(await collect(issued));
        if (typeof code?.code !== "string" || !code.code)
          throw new Error("no code in the response");
      } catch (error) {
        code = undefined;
        deps.log(
          `Could not issue a sign-in code (${error.message}). Run pocketcontext-sites login-code --db PATH.`,
        );
      }
      if (controller.signal.aborted) return;
      deps.log(
        tunnelInstructions({
          address: served.address,
          port: options.port,
          code: code?.code,
          expires: code?.expires,
        }),
      );
    }
    deps.log(
      `Edit ui/src for ${options.publicDomain ? "live Vite updates (refresh browser)" : "hot updates"}${options.watchGo ? " and Go files for automatic backend rebuilds" : ""}. Press Ctrl-C to stop all development processes${options.tunnel ? ", including the tunnel" : ""}.\n`,
    );
    const result = await Promise.race(stopped);
    if (result) throw new Error(result);
  } catch (error) {
    if (!controller.signal.aborted) throw error;
  } finally {
    stopGoWatch?.();
    // The tunnel goes first so nobody reaches a server that is shutting down.
    await terminate(tunnel);
    await stopBackendGracefully();
    await terminate(frontend);
    deps.signals.off("SIGINT", onSignal);
    deps.signals.off("SIGTERM", onSignal);
  }
}

if (
  process.argv[1] &&
  pathToFileURL(resolve(process.argv[1])).href === import.meta.url
) {
  if (process.argv.slice(2).includes("--help")) console.log(usage);
  else
    run(process.argv.slice(2)).catch((error) => {
      console.error(error.message);
      process.exitCode = 1;
    });
}
