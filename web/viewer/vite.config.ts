import { defineConfig } from "vite";

export default defineConfig({
  server: {
    port: 5173,
    // The page expects to come from the StreamForge server.
    proxy: {
      "/api": "http://127.0.0.1:8080",
      "/ws": { target: "http://127.0.0.1:8080", ws: true },
    },
  },
  test: {
    environment: "jsdom",
  },
});
