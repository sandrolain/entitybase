import { resolve } from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vitest/config";
import { licensesPlugin } from "./licenses.ts";

function dashboardHtmlPlugin(): Plugin {
  return {
    name: "dashboard-index-html",
    generateBundle(_options, bundle) {
      const html = bundle["app/index.html"];
      if (html?.type !== "asset") return;
      delete bundle["app/index.html"];
      html.fileName = "index.html";
      bundle["index.html"] = html;
    },
  };
}

export default defineConfig(({ command }) => ({
  root: resolve(import.meta.dirname, "app"),
  base: command === "build" ? "./" : "/app/",
  plugins: [
    react(),
    tailwindcss(),
    ...(command === "build" ? [licensesPlugin()] : []),
    ...(command === "build" ? [dashboardHtmlPlugin()] : []),
  ],
  build: {
    outDir: resolve(import.meta.dirname, "../internal/adminui/dist-app"),
    emptyOutDir: true,
    sourcemap: false,
    modulePreload: { polyfill: false },
    assetsInlineLimit: 0,
    chunkSizeWarningLimit: 700,
    rollupOptions: { input: resolve(import.meta.dirname, "app/index.html") },
  },
  test: {
    environment: "jsdom",
    setupFiles: "../src/test-setup.ts",
    testTimeout: 15_000,
  },
  server: {
    port: 5174,
    strictPort: true,
    fs: { allow: [resolve(import.meta.dirname)] },
    proxy: {
      "/api": "http://127.0.0.1:8080",
      "/app/config.json": {
        target: "http://127.0.0.1:8080",
        rewrite: () => "/app/config.json",
      },
    },
  },
}));
