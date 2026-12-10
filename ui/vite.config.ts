import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath } from "node:url";
import { isIP } from "node:net";
import { resolve } from "node:path";

const rootDir = fileURLToPath(new URL(".", import.meta.url));
const publicDomain = process.env.POCKETCONTEXT_SITES_DEV_PUBLIC_DOMAIN;
if (
  publicDomain &&
  (publicDomain.length > 253 ||
    !publicDomain.includes(".") ||
    isIP(publicDomain) ||
    !publicDomain
      .split(".")
      .every((part) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(part)))
) {
  throw new Error(
    "POCKETCONTEXT_SITES_DEV_PUBLIC_DOMAIN must be an explicit lowercase DNS hostname",
  );
}

export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    rollupOptions: {
      input: {
        main: resolve(rootDir, "index.html"),
      },
      output: {
        // Filenames must match pocketcontext-core appserver.ReaderAssetName:
        // ^[A-Za-z0-9_-]+\.(js|css|woff2|svg)$
        entryFileNames: "assets/[name]-[hash].js",
        chunkFileNames: "assets/[name]-[hash].js",
        assetFileNames: "assets/[name]-[hash][extname]",
      },
    },
  },
  server: {
    host: "127.0.0.1",
    port: 5175,
    strictPort: true,
    cors: false,
    fs: { strict: true, allow: [rootDir] },
    hmr: publicDomain
      ? {
          protocol: "wss",
          host: publicDomain,
          clientPort: 443,
          path: "/__ui_hmr",
        }
      : {
          path: "/__ui_hmr",
          clientPort: Number(process.env.POCKETCONTEXT_SITES_DEV_PORT || 8106),
        },
  },
  test: {
    include: ["src/**/*.test.{ts,tsx}"],
    environment: "jsdom",
    setupFiles: ["./src/test-setup.ts"],
  },
});
