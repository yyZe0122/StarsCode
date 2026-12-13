import { defineConfig } from "vite";

// Only emit files compiled from this UI, without local environment or public files.
export default defineConfig({
  envDir: false,
  publicDir: false,
  build: { emptyOutDir: true },
});
