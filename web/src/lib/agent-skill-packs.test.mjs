import { buildWorkerSkillPacks, hasUsableBrowserToolSurface, isPlaywrightBrowserMCP } from "./agent-skill-packs.ts";
import assert from "node:assert/strict";
import test from "node:test";

const base = {
  agentKey: "worker",
  skillNames: ["api-security", "web-injection-review", "web-ssrf-review", "web-authz-review", "web-xss-review"],
  boundToolKeys: ["save_task_credential", "list_task_credentials"],
  codeFixedToolNames: ["Bash", "WebFetch"],
  browserAvailable: false,
};

test("worker Web/API pack requires the effective credential tools", () => {
  const packs = buildWorkerSkillPacks(base);
  assert.deepEqual(packs[0].skills, ["api-security", "web-injection-review", "web-ssrf-review", "web-authz-review"]);
  assert.deepEqual(packs[0].blocked, []);

  const withoutCredentials = buildWorkerSkillPacks({ ...base, boundToolKeys: [] });
  assert.deepEqual(withoutCredentials[0].blocked, ["web-authz-review"]);
  assert.equal(withoutCredentials[0].skills.includes("web-authz-review"), false);
});

test("DOM pack is recommended only with a usable browser surface", () => {
  assert.equal(buildWorkerSkillPacks(base)[1].skills.length, 0);
  assert.deepEqual(buildWorkerSkillPacks(base)[1].blocked, ["web-xss-review"]);
  const withBrowser = buildWorkerSkillPacks({ ...base, browserAvailable: true });
  assert.deepEqual(withBrowser[1].skills, ["web-xss-review"]);
});

test("non-worker roles receive no worker pack", () => {
  assert.deepEqual(buildWorkerSkillPacks({ ...base, agentKey: "reporter" }), []);
});

test("browser detection follows the shared-browser MCP identity and effective tools", () => {
  assert.equal(
    isPlaywrightBrowserMCP({
      name: "browser",
      transport: "stdio",
      command: "npx",
      args: ["@playwright/mcp"],
      enabled: true,
    }),
    true,
  );
  assert.equal(
    isPlaywrightBrowserMCP({ name: "custom", transport: "stdio", command: "playwright-mcp", enabled: true }),
    false,
  );
  assert.equal(hasUsableBrowserToolSurface(["browser_navigate", "browser_snapshot"], undefined), true);
  assert.equal(hasUsableBrowserToolSurface(["browser_navigate", "browser_snapshot"], ["browser_snapshot"]), false);
});
