import { defineConfig } from "vitest/config";

// These tests start bin/knoten on invented notes in a temporary folder. `make web-test` builds it first.
export default defineConfig({
  test: { include: ["server-tests/**/*.test.ts"], testTimeout: 60_000, hookTimeout: 60_000 },
});
