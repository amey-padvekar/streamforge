import { defineConfig } from "vite";

// Builds the library that other websites import. The page itself uses vite.config.ts.
export default defineConfig({
  publicDir: false,
  build: {
    outDir: "dist/sdk",
    lib: { entry: "src/sdk.ts", formats: ["es"], fileName: () => "viewer.js" },
  },
});
