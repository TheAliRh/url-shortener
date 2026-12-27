import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// In dev, /api is proxied to the Go server, so the browser sees one origin (no CORS setup needed).
export default defineConfig({
  plugins: [react()],
  test: { environment: "jsdom", setupFiles: "./src/test-setup.js" },
  server: { proxy: { "/api": "http://localhost:8080" } },
});