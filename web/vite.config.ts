/// <reference types="vitest/config" />
import { defineConfig, searchForWorkspaceRoot } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "path";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks: {
          // Vendor: TanStack (router + query)
          "vendor-tanstack": [
            "@tanstack/react-router",
            "@tanstack/react-query",
          ],
          // Vendor: D3 (heavy — only needed by DAG + charts)
          "vendor-d3": ["d3"],
          // Vendor: UI utilities
          "vendor-ui": [
            "class-variance-authority",
            "clsx",
            "tailwind-merge",
            "lucide-react",
          ],
        },
      },
    },
  },
  server: {
    // Kingdom's origin is a loopback IP; localhost is kept for agent content.
    host: "127.0.0.1",
    port: 5173,
    // The app imports the theme contract, which lives outside web/.
    fs: {
      allow: [searchForWorkspaceRoot(__dirname), path.resolve(__dirname, "../contracts/theme")],
    },
    proxy: {
      "/api": {
        target: "http://127.0.0.1:8080",
        changeOrigin: false,
      },
      "/healthz": {
        target: "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
  test: {
    globals: true,
    // jsdom plus the storage Node 26 would otherwise mask; see the module doc.
    environment: "./src/test/jsdom-storage-env.ts",
    setupFiles: "./src/test/setup.ts",
    // Only there to stop a test that hangs. A busy machine must not fail one.
    testTimeout: 20_000,
  },
});
