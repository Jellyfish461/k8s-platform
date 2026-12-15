import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./e2e",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 240_000,
  expect: {
    timeout: 20_000,
  },
  reporter: [["list"]],
  outputDir: "test-results",
  use: {
    baseURL: process.env.PLATFORM_BASE_URL,
    headless: true,
    trace: "retain-on-failure",
  },
});
