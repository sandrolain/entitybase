import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig(({ command }) => ({
  base: command === "build" ? "./" : "/ui/",
  plugins: [react(), tailwindcss()],
  build: {
    outDir: "../internal/adminui/dist",
    emptyOutDir: true,
    sourcemap: false,
    modulePreload: { polyfill: false },
    assetsInlineLimit: 0,
  },
  test: {
    environment: "jsdom",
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
