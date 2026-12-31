export type WorkerSkillPackId = "web-api" | "browser-dom";

export interface WorkerSkillPack {
  id: WorkerSkillPackId;
  skills: string[];
  blocked: string[];
}

interface SkillRequirement {
  name: string;
  builtins?: string[];
  tools?: string[];
  browser?: boolean;
}

const WEB_API_PACK: SkillRequirement[] = [
  { name: "api-security", builtins: ["Bash"] },
  { name: "web-injection-review", builtins: ["Bash"] },
  { name: "web-ssrf-review", builtins: ["Bash"] },
  { name: "web-authz-review", builtins: ["Bash"], tools: ["save_task_credential", "list_task_credentials"] },
];

const BROWSER_DOM_PACK: SkillRequirement[] = [{ name: "web-xss-review", browser: true }];

export interface WorkerSkillPackInput {
  agentKey: string;
  skillNames: string[];
  boundToolKeys: string[];
  codeFixedToolNames: string[];
  browserAvailable: boolean;
}

// Build recommendations only from the Skills that exist and whose required
// capabilities are in this Agent's effective tool surface. Missing tools make a
// Skill "blocked" instead of authorizing a method the Agent cannot execute.
export function buildWorkerSkillPacks(input: WorkerSkillPackInput): WorkerSkillPack[] {
  if (input.agentKey !== "worker") return [];
  const skills = new Set(input.skillNames);
  const tools = new Set(input.boundToolKeys);
  const builtins = new Set(input.codeFixedToolNames);
  const resolve = (id: WorkerSkillPackId, requirements: SkillRequirement[]): WorkerSkillPack => {
    const available: string[] = [];
    const blocked: string[] = [];
    for (const requirement of requirements) {
      if (!skills.has(requirement.name)) continue;
      const missing =
        (requirement.builtins ?? []).some((name) => !builtins.has(name)) ||
        (requirement.tools ?? []).some((name) => !tools.has(name)) ||
        (requirement.browser === true && !input.browserAvailable);
      if (missing) blocked.push(requirement.name);
      else available.push(requirement.name);
    }
    return { id, skills: available, blocked };
  };
  return [resolve("web-api", WEB_API_PACK), resolve("browser-dom", BROWSER_DOM_PACK)];
}

export interface BrowserMCPInput {
  name: string;
  transport: string;
  command?: string;
  args?: string[];
  enabled: boolean;
  tools?: string[];
}

export function isPlaywrightBrowserMCP(server: BrowserMCPInput): boolean {
  if (!server.enabled || server.name !== "browser" || server.transport !== "stdio") return false;
  const line = `${server.command ?? ""} ${(server.args ?? []).join(" ")}`;
  return line.includes("playwright-mcp") || line.includes("@playwright/mcp");
}

function toolBasename(name: string): string {
  const marker = name.lastIndexOf("__");
  return marker >= 0 ? name.slice(marker + 2) : name;
}

// The DOM review needs at least navigation and a DOM snapshot. A whitelist can
// narrow the server's discovered tools, so check the effective names rather
// than only checking that an MCP row exists.
export function hasUsableBrowserToolSurface(
  discovered: string[] | undefined,
  whitelist: string[] | undefined,
): boolean {
  const effective = whitelist && whitelist.length > 0 ? whitelist : (discovered ?? []);
  let navigate = false;
  let snapshot = false;
  for (const name of effective) {
    const base = toolBasename(name);
    if (base === "browser_navigate") navigate = true;
    if (base === "browser_snapshot") snapshot = true;
  }
  return navigate && snapshot;
}
