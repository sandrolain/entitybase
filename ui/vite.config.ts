import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";
import { licensesPlugin } from "./licenses.ts";

export default defineConfig(({ command }) => ({
  base: command === "build" ? "./" : "/ui/",
  plugins: [
    react(),
    tailwindcss(),
    ...(command === "build" ? [licensesPlugin()] : []),
  ],
  build: {
    outDir: "../internal/adminui/dist",
    emptyOutDir: true,
    sourcemap: false,
    modulePreload: { polyfill: false },
    assetsInlineLimit: 0,
    // The page is served locally or on a private network, so one file is fine.
    chunkSizeWarningLimit: 700,
  },
  test: {
    environment: "jsdom",
    setupFiles: "./src/test-setup.ts",
    testTimeout: 15_000,
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      "/_admin": "http://127.0.0.1:8081",
      "/ui/config.json": "http://127.0.0.1:8081",
    },
  },
}));
