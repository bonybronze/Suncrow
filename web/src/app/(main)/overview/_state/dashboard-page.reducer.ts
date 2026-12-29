import { mergePatch, setSlice } from "@/lib/reducers/slice";
import type {
  Activity,
  AssetOverview,
  Finding,
  FindingStats,
  InterceptPending,
  LLMProfile,
  ProxyCoverageResponse,
  ScanJob,
  ScanNode,
  Settings,
  Stats,
  Task,
  TrafficExchange,
  UsageStats,
} from "@/lib/types";

/** "all" = every profile; a number (or null for the default bucket) = one profile. */
export type TokenTab = number | null | "all";
export type TokenDays = 7 | 30 | 90 | 180 | 365;

/** Fast-poll sources (every 5s), fetched together and applied in one dispatch. */
export type DashboardLive = {
  findings: Finding[];
  findingStats: FindingStats | null;
  stats: Stats | null;
  settings: Settings | null;
  pending: InterceptPending[];
  pendingTotal: number;
  activity: Activity[];
};

/** Slow-poll sources (every 15s): traffic, assets and mostly static system config. */
export type DashboardSystem = {
  traffic: TrafficExchange[];
  assetCounts: Record<string, number>;
  llmProfiles: LLMProfile[];
  usageStats: UsageStats | null;
};

export type DashboardTasks = {
  total: number;
  byStatus: Record<string, number>;
  recent: Task[];
};

/** Operational sources: scan plane, coverage and asset-level rollups. */
export type DashboardOps = {
  assetOverview: AssetOverview | null;
  scanNodes: ScanNode[];
  scanNodeStats: { nodes: number; online: number; active_leases: number; running_runs: number } | null;
  scanJobs: ScanJob[];
  scanJobTotal: number;
  proxyCoverage: ProxyCoverageResponse | null;
};

export type TokenView = {
  tab: TokenTab;
  days: TokenDays;
};

export type DashboardPageState = {
  tasks: DashboardTasks;
  live: DashboardLive;
  system: DashboardSystem;
  ops: DashboardOps;
  tokenView: TokenView;
};

export type DashboardPageAction =
  | { type: "tasksLoaded"; tasks: DashboardTasks }
  | { type: "livePatched"; patch: Partial<DashboardLive> }
  | { type: "systemPatched"; patch: Partial<DashboardSystem> }
  | { type: "opsPatched"; patch: Partial<DashboardOps> }
  | { type: "tokenViewChanged"; patch: Partial<TokenView> };

export const initialDashboardPageState: DashboardPageState = {
  tasks: { total: 0, byStatus: {}, recent: [] },
  live: {
    findings: [],
    findingStats: null,
    stats: null,
    settings: null,
    pending: [],
    pendingTotal: 0,
    activity: [],
  },
  system: {
    traffic: [],
    assetCounts: {},
    llmProfiles: [],
    usageStats: null,
  },
  ops: {
    assetOverview: null,
    scanNodes: [],
    scanNodeStats: null,
    scanJobs: [],
    scanJobTotal: 0,
    proxyCoverage: null,
  },
  tokenView: { tab: "all", days: 30 },
};

export function dashboardPageReducer(state: DashboardPageState, action: DashboardPageAction): DashboardPageState {
  switch (action.type) {
    case "tasksLoaded":
      return JSON.stringify(action.tasks) === JSON.stringify(state.tasks) ? state : { ...state, tasks: action.tasks };
    case "livePatched": {
      const live = { ...state.live, ...action.patch };
      return JSON.stringify(live) === JSON.stringify(state.live) ? state : { ...state, live };
    }
    case "systemPatched": {
      const system = { ...state.system, ...action.patch };
      return JSON.stringify(system) === JSON.stringify(state.system) ? state : { ...state, system };
    }
    case "opsPatched": {
      const ops = { ...state.ops, ...action.patch };
      return JSON.stringify(ops) === JSON.stringify(state.ops) ? state : { ...state, ops };
    }
    case "tokenViewChanged":
      return setSlice(state, "tokenView", mergePatch(state.tokenView, action.patch));
  }
}
