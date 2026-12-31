"use client";

import * as React from "react";

import Link from "next/link";

import {
  BugIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ChevronUpIcon,
  ExternalLinkIcon,
  FilePlus2Icon,
  Loader2Icon,
  RadarIcon,
  ShieldAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { RiskExposureOverview as RiskExposureOverviewData, RiskIntelQueueItem, RiskLead } from "@/lib/types";
import { cn } from "@/lib/utils";

const LEAD_PAGE_SIZE = 50;
const GROUP_PAGE_SIZE = 10;

function versionAttemptLabel(outcome?: string): string {
  switch (outcome) {
    case "queued":
      return t("Collection queued");
    case "in_progress":
      return t("Collection running");
    case "confirmed":
      return t("Confirmed by version evidence");
    case "not_applicable":
      return t("Excluded by version evidence");
    case "still_unverified":
      return t("No unambiguous version signal");
    case "conflict":
      return t("Conflicting version evidence");
    case "collection_failed":
      return t("Collection failed");
    case "blocked_no_url":
      return t("HTTP URL missing");
    case "blocked_no_task":
      return t("Live task scope missing");
    case "queue_full":
      return t("Collection queue is full");
    default:
      return t("Not attempted");
  }
}

const GROUP_COLS = "md:grid-cols-[minmax(0,1.35fr)_minmax(0,0.85fr)_minmax(0,1.25fr)_minmax(0,1fr)_16px]";
const LEAD_COLS = "md:grid-cols-[minmax(0,1.6fr)_minmax(0,1.1fr)_minmax(0,1fr)]";

function parseDate(value: string): Date | null {
  if (!value) return null;
  const d = new Date(value.length <= 10 ? `${value}T00:00:00` : value);
  return Number.isNaN(d.getTime()) ? null : d;
}

function exposureDays(value: string): number | null {
  const d = parseDate(value);
  if (!d) return null;
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  return Math.max(0, Math.floor((today.getTime() - d.getTime()) / 86_400_000));
}

function shortDay(value: string): string {
  return value ? value.slice(0, 10) : "";
}

function isLongUnfixed(value?: string): boolean {
  if (!value) return false;
  const d = parseDate(value);
  if (!d) return false;
  return Date.now() - d.getTime() > 3 * 365.25 * 86_400_000;
}

function severityDot(severity: string): string {
  switch (severity) {
    case "critical":
      return "bg-rose-500";
    case "high":
      return "bg-orange-500";
    case "medium":
      return "bg-amber-400";
    case "low":
      return "bg-sky-400";
    default:
      return "bg-muted-foreground/40";
  }
}

function leadReasonLabel(reason: string): string {
  return reason === "version_conflict" ? t("Version conflict") : t("Version missing");
}

function SummaryStat({
  label,
  value,
  sub,
  icon: Icon,
  tone,
}: {
  label: string;
  value: React.ReactNode;
  sub: React.ReactNode;
  icon: React.ComponentType<{ className?: string }>;
  tone?: string;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5 px-4 py-3">
      <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
        <Icon className={cn("size-3.5 shrink-0", tone ?? "text-muted-foreground")} />
        <span className="truncate">{label}</span>
      </div>
      <div className={cn("text-2xl font-semibold leading-tight tabular-nums", tone)}>{value}</div>
      <div className="truncate text-[11px] text-muted-foreground">{sub}</div>
    </div>
  );
}

export function RiskExposureWorkbench({
  companyId,
  refreshKey,
}: {
  companyId: number | null;
  refreshKey?: string | number;
}) {
  const [data, setData] = React.useState<RiskExposureOverviewData | null>(null);
  const [error, setError] = React.useState("");
  const [loading, setLoading] = React.useState(true);
  const [groupOffset, setGroupOffset] = React.useState(0);
  const [groupLoading, setGroupLoading] = React.useState(false);
  const [coverageOpen, setCoverageOpen] = React.useState(false);
  const [selectedKey, setSelectedKey] = React.useState("");
  const [leads, setLeads] = React.useState<RiskLead[]>([]);
  const [leadTotal, setLeadTotal] = React.useState(0);
  const [leadHasMore, setLeadHasMore] = React.useState(false);
  const [leadLoading, setLeadLoading] = React.useState(false);
  const [leadError, setLeadError] = React.useState("");
  const leadRequestSeq = React.useRef(0);
  const groupRequestSeq = React.useRef(0);
  const [confirmedItems, setConfirmedItems] = React.useState<RiskIntelQueueItem[]>([]);
  const [confirmedLoading, setConfirmedLoading] = React.useState(false);
  const [collectingLead, setCollectingLead] = React.useState<number | null>(null);
  const [creatingFinding, setCreatingFinding] = React.useState<number | null>(null);

  React.useEffect(() => {
    void refreshKey;
    let cancelled = false;
    const seq = ++groupRequestSeq.current;
    setGroupLoading(false);
    leadRequestSeq.current += 1;
    setSelectedKey("");
    setGroupOffset(0);
    setLeads([]);
    setLeadTotal(0);
    setLeadHasMore(false);
    setLeadError("");
    setLoading(true);
    api
      .riskExposureOverview(companyId, { groupLimit: GROUP_PAGE_SIZE, groupOffset: 0 })
      .then((next) => {
        if (cancelled || seq !== groupRequestSeq.current) return;
        setData(next);
        setGroupOffset(next.summary.lead_group_offset ?? 0);
        setError("");
      })
      .catch((err) => {
        if (cancelled || seq !== groupRequestSeq.current) return;
        setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (!cancelled && seq === groupRequestSeq.current) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [companyId, refreshKey]);

  const confirmedCVEs = data?.summary.confirmed.cves ?? 0;

  React.useEffect(() => {
    void refreshKey;
    if (!confirmedCVEs) {
      setConfirmedItems([]);
      return;
    }
    let cancelled = false;
    setConfirmedLoading(true);
    api
      .riskMatches({ companyId, limit: 100 })
      .then((page) => {
        if (cancelled) return;
        setConfirmedItems(page.items ?? []);
      })
      .catch(() => {
        if (!cancelled) setConfirmedItems([]);
      })
      .finally(() => {
        if (!cancelled) setConfirmedLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [companyId, confirmedCVEs, refreshKey]);

  const toggleGroup = React.useCallback(
    async (productKey: string) => {
      if (productKey === selectedKey) {
        leadRequestSeq.current += 1;
        setSelectedKey("");
        setLeads([]);
        setLeadTotal(0);
        setLeadHasMore(false);
        setLeadError("");
        return;
      }
      const seq = ++leadRequestSeq.current;
      setSelectedKey(productKey);
      setLeads([]);
      setLeadTotal(0);
      setLeadHasMore(false);
      setLeadError("");
      setLeadLoading(true);
      try {
        const page = await api.riskLeads({
          companyId,
          productKey,
          limit: LEAD_PAGE_SIZE,
          offset: 0,
        });
        if (seq !== leadRequestSeq.current) return;
        setLeads(page.leads);
        setLeadTotal(page.total);
        setLeadHasMore(page.has_more);
      } catch (err) {
        if (seq !== leadRequestSeq.current) return;
        setLeadError(err instanceof Error ? err.message : String(err));
      } finally {
        if (seq === leadRequestSeq.current) setLeadLoading(false);
      }
    },
    [companyId, selectedKey],
  );

  const loadMoreLeads = React.useCallback(async () => {
    if (!selectedKey || leadLoading || !leadHasMore) return;
    const seq = ++leadRequestSeq.current;
    setLeadLoading(true);
    try {
      const page = await api.riskLeads({
        companyId,
        productKey: selectedKey,
        limit: LEAD_PAGE_SIZE,
        offset: leads.length,
      });
      if (seq !== leadRequestSeq.current) return;
      setLeads((current) => [...current, ...page.leads]);
      setLeadTotal(page.total);
      setLeadHasMore(page.has_more);
    } catch (err) {
      if (seq !== leadRequestSeq.current) return;
      setLeadError(err instanceof Error ? err.message : String(err));
    } finally {
      if (seq === leadRequestSeq.current) setLeadLoading(false);
    }
  }, [companyId, leadHasMore, leadLoading, leads.length, selectedKey]);

  const goToGroupOffset = React.useCallback(
    async (nextOffset: number) => {
      if (groupLoading || nextOffset < 0) return;
      const seq = ++groupRequestSeq.current;
      leadRequestSeq.current += 1;
      setSelectedKey("");
      setLeads([]);
      setLeadTotal(0);
      setLeadHasMore(false);
      setLeadError("");
      setGroupLoading(true);
      try {
        const next = await api.riskExposureOverview(companyId, {
          groupLimit: GROUP_PAGE_SIZE,
          groupOffset: nextOffset,
        });
        if (seq !== groupRequestSeq.current) return;
        setData(next);
        setGroupOffset(next.summary.lead_group_offset ?? 0);
        setError("");
      } catch (err) {
        if (seq !== groupRequestSeq.current) return;
        toast.error(t("Failed to load exposure overview"), {
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        if (seq === groupRequestSeq.current) setGroupLoading(false);
      }
    },
    [companyId, groupLoading],
  );

  const refreshAfterCollection = React.useCallback(
    async (productKey: string) => {
      const seq = ++groupRequestSeq.current;
      try {
        const [overview, page] = await Promise.all([
          api.riskExposureOverview(companyId, {
            groupLimit: GROUP_PAGE_SIZE,
            groupOffset,
          }),
          selectedKey === productKey
            ? api.riskLeads({ companyId, productKey, limit: LEAD_PAGE_SIZE, offset: 0 })
            : Promise.resolve(null),
        ]);
        if (seq !== groupRequestSeq.current) return;
        setData(overview);
        setGroupOffset(overview.summary.lead_group_offset ?? 0);
        if (!overview.summary.lead_groups.some((group) => group.product_key === selectedKey)) {
          setSelectedKey("");
          setLeads([]);
          setLeadTotal(0);
          setLeadHasMore(false);
        }
        if (page && selectedKey === productKey) {
          setLeads(page.leads);
          setLeadTotal(page.total);
          setLeadHasMore(page.has_more);
        }
      } catch {
        // Collection remains visible through the next explicit refresh.
      }
    },
    [companyId, groupOffset, selectedKey],
  );

  const collectVersion = React.useCallback(
    async (lead: RiskLead) => {
      if (collectingLead !== null) return;
      setCollectingLead(lead.id);
      try {
        const result = await api.collectRiskVersionEvidence(lead.asset_ref_id, lead.product_key);
        setLeads((current) =>
          current.map((item) =>
            item.id === lead.id
              ? {
                  ...item,
                  version_gap_id: result.gap.id,
                  version_gap_status: result.gap.status,
                  version_attempt_count: result.gap.attempt_count,
                  version_last_attempt_at: result.gap.last_attempt_at,
                  version_last_attempt_outcome: result.gap.last_attempt_outcome,
                  version_last_attempt_detail: result.gap.last_attempt_detail,
                  version_close_reason: result.gap.close_reason,
                }
              : item,
          ),
        );
        if (result.started) {
          toast.success(t("Version evidence collection started"));
        } else {
          toast.message(t("Version evidence collection did not start"), {
            description: versionAttemptLabel(result.reason),
          });
        }
        window.setTimeout(() => void refreshAfterCollection(lead.product_key), 5_000);
        window.setTimeout(() => void refreshAfterCollection(lead.product_key), 18_000);
      } catch (err) {
        toast.error(t("Version evidence collection failed"), {
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setCollectingLead(null);
      }
    },
    [collectingLead, refreshAfterCollection],
  );

  const createFinding = React.useCallback(
    async (item: RiskIntelQueueItem) => {
      if (creatingFinding !== null) return;
      setCreatingFinding(item.id);
      try {
        const link = await api.riskMatchCreateFinding(item.id, {
          note: t("Created from version-evidence review"),
          idempotency_key: `risk-version-${item.id}`,
        });
        toast.success(t("Risk converted to finding #{id}", { id: link.finding_id }));
        const page = await api.riskMatches({ companyId, limit: 100 });
        setConfirmedItems(page.items ?? []);
      } catch (err) {
        toast.error(t("Failed to create finding"), {
          description: err instanceof Error ? err.message : String(err),
        });
      } finally {
        setCreatingFinding(null);
      }
    },
    [companyId, creatingFinding],
  );

  if (!data) {
    if (error && !loading) {
      return (
        <Card className="border-rose-500/30 bg-rose-500/5 p-3 text-xs text-rose-500">
          {t("Failed to load exposure overview")}: {error}
        </Card>
      );
    }
    return (
      <div className="flex flex-col gap-3">
        <Skeleton className="h-[96px] rounded-xl" />
        <Skeleton className="h-[64px] rounded-xl" />
        <Skeleton className="min-h-[240px] flex-1 rounded-xl" />
      </div>
    );
  }

  const { coverage, summary } = data;
  const overdueTotal = summary.overdue_kev.confirmed_cves + summary.overdue_kev.lead_cves;
  const hasExposure = summary.confirmed.rows > 0 || summary.leads.rows > 0;
  const activeGroup = summary.lead_groups.find((group) => group.product_key === selectedKey) ?? null;
  const groupTotal = summary.lead_group_total ?? summary.lead_groups.length;
  const groupLimit = summary.lead_group_limit || GROUP_PAGE_SIZE;
  const currentGroupOffset = summary.lead_group_offset ?? 0;
  const groupPage = Math.floor(currentGroupOffset / groupLimit) + 1;
  const groupPages = Math.max(1, Math.ceil(groupTotal / groupLimit));

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      <Card className="overflow-hidden p-0">
        <div className="grid grid-cols-2 divide-border md:grid-cols-4 md:divide-x">
          <SummaryStat
            label={t("Confirmed affected CVEs")}
            value={summary.confirmed.cves}
            sub={t("{count} assets · {rows} matches", {
              count: summary.confirmed.assets,
              rows: summary.confirmed.rows,
            })}
            icon={BugIcon}
            tone="text-rose-500"
          />
          <SummaryStat
            label={t("Version to verify (assets)")}
            value={summary.leads.assets}
            sub={t("{count} CVEs · {rows} product leads", { count: summary.leads.cves, rows: summary.leads.rows })}
            icon={ShieldAlertIcon}
            tone="text-amber-500"
          />
          <SummaryStat
            label={t("Overdue KEV in scope")}
            value={overdueTotal}
            sub={t("confirmed {confirmed} · to verify {lead}", {
              confirmed: summary.overdue_kev.confirmed_cves,
              lead: summary.overdue_kev.lead_cves,
            })}
            icon={RadarIcon}
            tone={overdueTotal > 0 ? "text-rose-500" : "text-muted-foreground"}
          />
          <SummaryStat
            label={t("Processed matches")}
            value={summary.processed_matches}
            sub={t("{count} linked findings", { count: summary.linked_finding_matches })}
            icon={ShieldAlertIcon}
          />
        </div>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t px-4 py-2 text-[11px] text-muted-foreground">
          <span className="font-medium text-foreground/80">{t("Coverage facts")}</span>
          <span className="tabular-nums">
            {t("External assets {external}", { external: coverage.external_assets })}
          </span>
          <span className="tabular-nums">
            {t("Technologies collected {tech}", { tech: coverage.with_technologies })}
          </span>
          <span className="tabular-nums">
            {t("Structured version/CPE {structured}", { structured: coverage.with_structured })}
          </span>
          <span className="tabular-nums">
            {t("Parseable versions {known}", { known: coverage.with_known_version })}
          </span>
          <span className="tabular-nums">
            {t("Mapped to NVD products {mapped}", { mapped: coverage.mapped_to_rule_products })}
          </span>
          <span className="tabular-nums">{t("Rules cover {rules} CVEs", { rules: coverage.rule_cves })}</span>
          <span
            className="rounded bg-muted px-1.5 py-0.5 tabular-nums"
            title={t("Latest result per CVE, asset and product after version-evidence collection")}
          >
            {t(
              "Version checks: {confirmed} confirmed · {excluded} excluded · {pending} pending · {closed} gaps closed",
              {
                confirmed: summary.version_evidence.confirmed,
                excluded: summary.version_evidence.not_applicable,
                pending: summary.version_evidence.still_unverified + summary.version_evidence.conflicts,
                closed: summary.version_evidence.gaps_closed,
              },
            )}
          </span>
          <button
            type="button"
            aria-expanded={coverageOpen}
            onClick={() => setCoverageOpen((value) => !value)}
            className="ml-auto inline-flex items-center gap-0.5 text-primary hover:underline"
          >
            {t("Details")}
            {coverageOpen ? <ChevronUpIcon className="size-3" /> : <ChevronDownIcon className="size-3" />}
          </button>
        </div>
        {coverageOpen ? (
          <div className="space-y-1 border-t bg-muted/20 px-4 py-2 text-[11px] text-muted-foreground">
            <div>
              {t(
                "Normalized components on {components} assets · parseable versions {known} · mappable to NVD products {mapped} (with version {mappedKnown}) · rules cover {rules} CVEs",
                {
                  components: coverage.with_components,
                  known: coverage.with_known_version,
                  mapped: coverage.mapped_to_rule_products,
                  mappedKnown: coverage.mapped_with_known_version,
                  rules: coverage.rule_cves,
                },
              )}
            </div>
            {!hasExposure ? (
              <div>
                {t(
                  "No determinable exposure yet: rules cover {rules} CVEs but assets lack verifiable version evidence (parseable versions on {known} assets). Next step: collect version evidence for product-tagged assets.",
                  { rules: coverage.rule_cves, known: coverage.with_known_version },
                )}
              </div>
            ) : null}
          </div>
        ) : null}
      </Card>

      <Card className="overflow-hidden p-0">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b px-4 py-2.5">
          <BugIcon className="size-4 text-rose-500" />
          <span className="text-sm font-medium">{t("Confirmed affected")}</span>
          <span className="truncate text-[11px] text-muted-foreground">
            {t("Version evidence matches the vulnerable range")}
          </span>
          <span className="ml-auto whitespace-nowrap text-[11px] tabular-nums text-muted-foreground">
            {t("{cves} CVEs · {assets} assets", {
              cves: summary.confirmed.cves,
              assets: summary.confirmed.assets,
            })}
          </span>
        </div>
        {summary.confirmed.cves === 0 ? (
          <div className="px-4 py-2.5 text-[11px] text-muted-foreground">
            {t("No confirmed exposure yet: no asset has version evidence matching a vulnerable range.")}
          </div>
        ) : (
          <div className="divide-y divide-border/50">
            {confirmedItems.slice(0, 12).map((item) => (
              <div
                key={item.id}
                className="grid grid-cols-1 gap-1 px-4 py-2 text-[11px] md:grid-cols-[minmax(0,1.5fr)_minmax(0,1.1fr)_auto_auto] md:items-center md:gap-3"
              >
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <a
                      href={`https://nvd.nist.gov/vuln/detail/${encodeURIComponent(item.cve_id)}`}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 font-mono hover:text-primary"
                    >
                      {item.cve_id}
                      <ExternalLinkIcon className="size-2.5" />
                    </a>
                    {item.kev ? (
                      <Badge variant="destructive" className="h-4 px-1 text-[9px]">
                        KEV
                      </Badge>
                    ) : null}
                    {item.kev_due_at ? (
                      <span className="text-[10px] text-amber-500">
                        {t("CISA due reference: {date}", { date: item.kev_due_at.slice(5) })}
                      </span>
                    ) : null}
                  </div>
                  <div className="mt-0.5 line-clamp-1 text-muted-foreground">{item.title}</div>
                </div>
                <Link
                  href={`/function/assets?plane=external&ref=${item.asset_ref_id}`}
                  className="truncate font-mono text-foreground/85 hover:text-primary"
                >
                  {item.asset_name || `${item.product} · #${item.asset_ref_id}`}
                </Link>
                <span className="whitespace-nowrap text-[10px] text-muted-foreground">
                  {item.first_matched_at ? t("Exposed since {date}", { date: shortDay(item.first_matched_at) }) : ""}
                </span>
                {item.linked_finding_count > 0 ? (
                  <span className="whitespace-nowrap text-[10px] text-emerald-600 dark:text-emerald-400">
                    {t("{count} findings", { count: item.linked_finding_count })}
                  </span>
                ) : (
                  <Button
                    variant="outline"
                    size="sm"
                    className="h-6 whitespace-nowrap px-2 text-[10px]"
                    disabled={creatingFinding !== null}
                    onClick={() => void createFinding(item)}
                  >
                    {creatingFinding === item.id ? (
                      <Loader2Icon className="size-3 animate-spin" />
                    ) : (
                      <FilePlus2Icon className="size-3" />
                    )}
                    {t("Create finding")}
                  </Button>
                )}
              </div>
            ))}
            {confirmedLoading ? (
              <div className="space-y-2 px-4 py-2">
                <Skeleton className="h-7 w-full" />
              </div>
            ) : null}
            <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-[11px]">
              <span className="text-muted-foreground">
                {t("Triage and evidence tracking stay in the advanced queue.")}
              </span>
              <Link href="/scan/risk-calendar?state=pending_review" className="text-primary hover:underline">
                {t("Open triage queue")}
              </Link>
            </div>
          </div>
        )}
      </Card>

      <Card className="flex min-h-0 flex-1 flex-col overflow-hidden p-0">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b px-4 py-2.5">
          <ShieldAlertIcon className="size-4 text-amber-500" />
          <span className="text-sm font-medium">{t("Version to verify")}</span>
          <span className="truncate text-[11px] text-muted-foreground">
            {t("Product present, version unrecorded — needs verification, not a vulnerability conclusion")}
          </span>
          <span className="ml-auto whitespace-nowrap text-[11px] tabular-nums text-muted-foreground">
            {t("{count} product groups", { count: groupTotal })}
          </span>
        </div>
        <div
          className={cn(
            "hidden gap-3 border-b bg-muted/20 px-4 py-1.5 text-[10px] font-medium text-muted-foreground md:grid",
            GROUP_COLS,
          )}
        >
          <span>{t("Product")}</span>
          <span>{t("Assets")}</span>
          <span>{t("CVEs & CISA due")}</span>
          <span>{t("Exposure age")}</span>
          <span />
        </div>
        <div
          className={cn(
            "min-h-0 flex-1 overflow-y-auto overscroll-contain transition-opacity",
            groupLoading && "opacity-60",
          )}
        >
          {summary.lead_groups.length === 0 ? (
            <div className="px-4 py-8 text-center text-xs text-muted-foreground">
              {t("No version-to-verify product leads in scope")}
            </div>
          ) : null}
          {summary.lead_groups.map((group) => {
            const active = selectedKey === group.product_key;
            const days = exposureDays(group.oldest_first_seen);
            const kevCVEs = group.kev_cves ?? 0;
            const overdue = group.overdue_kev_cves ?? 0;
            const nextDue = group.next_kev_due_at ?? "";
            return (
              <div key={group.product_key} className="border-b border-border/50 last:border-b-0">
                <button
                  type="button"
                  aria-expanded={active}
                  onClick={() => void toggleGroup(group.product_key)}
                  className={cn(
                    "relative flex w-full flex-col gap-1 px-4 py-2.5 pr-9 text-left transition-colors hover:bg-muted/30 md:grid md:items-center md:gap-3 md:pr-4",
                    GROUP_COLS,
                    active && "bg-muted/30",
                  )}
                >
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
                      <span className="truncate text-sm font-medium">{group.product_name}</span>
                      {group.confirmed_presence_assets > 0 ? (
                        <span className="shrink-0 rounded bg-emerald-500/10 px-1 text-[10px] text-emerald-600 dark:text-emerald-400">
                          {t("{count} confirmed present", { count: group.confirmed_presence_assets })}
                        </span>
                      ) : null}
                    </div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-x-2 text-[11px] text-muted-foreground md:hidden">
                      <span className="tabular-nums">{t("{count} assets", { count: group.assets })}</span>
                      <span className="tabular-nums">{t("{count} CVEs", { count: group.cves })}</span>
                      {kevCVEs > 0 ? (
                        <span className="tabular-nums text-rose-500">{t("{count} KEV", { count: kevCVEs })}</span>
                      ) : null}
                      {days !== null ? (
                        <span className="tabular-nums">{t("Exposed {days} days", { days })}</span>
                      ) : null}
                    </div>
                  </div>
                  <div className="hidden min-w-0 md:block">
                    <div className="text-sm font-medium tabular-nums">{group.assets}</div>
                    {group.confirmed_presence_assets > 0 ? (
                      <div className="truncate text-[10px] text-muted-foreground">
                        {t("{count} confirmed present", { count: group.confirmed_presence_assets })}
                      </div>
                    ) : null}
                  </div>
                  <div className="hidden min-w-0 md:block">
                    <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs tabular-nums">
                      <span className="font-medium">{t("{count} CVEs", { count: group.cves })}</span>
                      {kevCVEs > 0 ? (
                        <span className="rounded bg-rose-500/15 px-1 text-[10px] font-medium text-rose-500">
                          {t("{count} KEV", { count: kevCVEs })}
                        </span>
                      ) : null}
                    </div>
                    <div className="mt-0.5 flex flex-wrap items-center gap-x-2 text-[10px] text-muted-foreground">
                      {(group.max_cvss ?? 0) > 0 ? (
                        <span className="tabular-nums">
                          {t("Max CVSS {score}", { score: (group.max_cvss ?? 0).toFixed(1) })}
                        </span>
                      ) : null}
                      {overdue > 0 ? (
                        <span className="text-rose-500">{t("{count} KEV due passed", { count: overdue })}</span>
                      ) : nextDue ? (
                        <span className="text-amber-500">
                          {t("Next CISA due {date}", { date: shortDay(nextDue).slice(5) })}
                        </span>
                      ) : null}
                    </div>
                  </div>
                  <div className="hidden min-w-0 md:block">
                    {days !== null ? (
                      <div className="text-xs tabular-nums">{t("Exposed {days} days", { days })}</div>
                    ) : null}
                    {group.oldest_first_seen ? (
                      <div className="mt-0.5 truncate text-[10px] text-muted-foreground">
                        {t("Since {date}", { date: shortDay(group.oldest_first_seen) })}
                      </div>
                    ) : null}
                  </div>
                  <span className="absolute right-3 top-3 text-muted-foreground md:static md:justify-self-end">
                    {active ? <ChevronUpIcon className="size-4" /> : <ChevronDownIcon className="size-4" />}
                  </span>
                </button>
                {active ? (
                  <div className="px-3 pb-3 pt-1 md:px-4">
                    <div className="overflow-hidden rounded-lg border bg-background shadow-sm">
                      {leadError ? (
                        <div className="px-3 py-2 text-[11px] text-rose-500">
                          {t("Failed to load leads")}: {leadError}
                        </div>
                      ) : null}
                      {leadLoading && leads.length === 0 ? (
                        <div className="space-y-2 p-3">
                          <Skeleton className="h-9 w-full" />
                          <Skeleton className="h-9 w-full" />
                        </div>
                      ) : null}
                      {leads.length > 0 ? (
                        <div className="max-h-80 overflow-y-auto overscroll-contain">
                          <div
                            className={cn(
                              "sticky top-0 z-10 hidden gap-3 border-b bg-muted/50 px-3 py-1.5 text-[10px] text-muted-foreground md:grid",
                              LEAD_COLS,
                            )}
                          >
                            <span>{t("CVE")}</span>
                            <span>{t("Asset")}</span>
                            <span>{t("Exposure & CISA due")}</span>
                          </div>
                          {leads.map((lead) => {
                            const leadDays = exposureDays(lead.first_seen);
                            return (
                              <div
                                key={lead.id}
                                className={cn(
                                  "grid grid-cols-1 gap-1 border-b border-border/40 px-3 py-2 text-[11px] transition-colors last:border-b-0 hover:bg-muted/20 md:items-center md:gap-3",
                                  LEAD_COLS,
                                )}
                              >
                                <div className="min-w-0">
                                  <div className="flex flex-wrap items-center gap-1.5">
                                    <span
                                      className={cn("size-1.5 shrink-0 rounded-full", severityDot(lead.severity))}
                                    />
                                    <a
                                      href={`https://nvd.nist.gov/vuln/detail/${encodeURIComponent(lead.cve_id)}`}
                                      target="_blank"
                                      rel="noreferrer"
                                      className="inline-flex items-center gap-1 font-mono text-[11px] hover:text-primary"
                                    >
                                      {lead.cve_id}
                                      <ExternalLinkIcon className="size-2.5" />
                                    </a>
                                    <Badge variant="outline" className="h-4 px-1 text-[9px]">
                                      {leadReasonLabel(lead.reason)}
                                    </Badge>
                                    {lead.presence_state === "confirmed" ? (
                                      <Badge variant="secondary" className="h-4 px-1 text-[9px]">
                                        {t("Product confirmed present")}
                                      </Badge>
                                    ) : null}
                                    {lead.kev ? (
                                      <Badge variant="destructive" className="h-4 px-1 text-[9px]">
                                        KEV
                                      </Badge>
                                    ) : null}
                                    {lead.cvss > 0 ? (
                                      <span className="text-[10px] tabular-nums text-muted-foreground">
                                        {t("CVSS {score}", { score: lead.cvss.toFixed(1) })}
                                      </span>
                                    ) : null}
                                    {isLongUnfixed(lead.disclosed_at) ? (
                                      <span
                                        className="rounded border border-amber-500/40 px-1 text-[9px] text-amber-600 dark:text-amber-400"
                                        title={t("Disclosed more than 3 years ago and still exposed")}
                                      >
                                        {t("Long unfixed")}
                                      </span>
                                    ) : null}
                                  </div>
                                  <div className="mt-0.5 line-clamp-1 text-muted-foreground">{lead.title}</div>
                                </div>
                                <div className="min-w-0">
                                  <Link
                                    href={`/function/assets?plane=external&ref=${lead.asset_ref_id}`}
                                    className="block truncate font-mono text-[11px] text-foreground/85 hover:text-primary"
                                    title={lead.asset_name || lead.asset_url}
                                  >
                                    {lead.asset_name || lead.asset_url || `#${lead.asset_ref_id}`}
                                  </Link>
                                  {lead.company_name ? (
                                    <div className="truncate text-[10px] text-muted-foreground">
                                      {lead.company_name}
                                    </div>
                                  ) : null}
                                  <div className="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[10px] text-muted-foreground">
                                    <span>
                                      {t("{count} attempts", { count: lead.version_attempt_count ?? 0 })}
                                      {" · "}
                                      {versionAttemptLabel(lead.version_last_attempt_outcome)}
                                    </span>
                                    {lead.version_gap_status !== "closed" ? (
                                      <Button
                                        variant="outline"
                                        size="sm"
                                        className="h-5 px-1.5 text-[10px]"
                                        disabled={collectingLead !== null}
                                        title={lead.version_last_attempt_detail}
                                        onClick={() => void collectVersion(lead)}
                                      >
                                        {collectingLead === lead.id ? (
                                          <Loader2Icon className="size-2.5 animate-spin" />
                                        ) : null}
                                        {lead.version_attempt_count > 0 ? t("Retry version") : t("Collect version")}
                                      </Button>
                                    ) : null}
                                  </div>
                                </div>
                                <div className="min-w-0 text-[10px] text-muted-foreground">
                                  {leadDays !== null ? (
                                    <div className="tabular-nums">{t("Exposed {days} days", { days: leadDays })}</div>
                                  ) : null}
                                  <div className="mt-0.5 flex flex-wrap items-center gap-x-2">
                                    {lead.first_seen ? (
                                      <span>{t("Since {date}", { date: shortDay(lead.first_seen) })}</span>
                                    ) : null}
                                    {lead.kev_due_at ? (
                                      <span className="text-amber-500">
                                        {t("CISA due {date}", { date: shortDay(lead.kev_due_at).slice(5) })}
                                      </span>
                                    ) : null}
                                  </div>
                                </div>
                              </div>
                            );
                          })}
                        </div>
                      ) : null}
                      {!leadLoading && !leadError && leads.length === 0 ? (
                        <div className="px-3 py-3 text-center text-[11px] text-muted-foreground">
                          {t("No leads in this group")}
                        </div>
                      ) : null}
                      <div className="flex flex-wrap items-center gap-2 border-t bg-muted/20 px-3 py-2 text-[11px] text-muted-foreground">
                        <span>
                          {t(
                            "Use Collect version on an asset to run read-only evidence collection. Its affected CVEs are re-evaluated automatically; {count} assets remain in this group.",
                            {
                              count: activeGroup?.assets ?? 0,
                            },
                          )}
                        </span>
                        <span className="ml-auto text-[10px] tabular-nums">
                          {t("{shown} of {total}", { shown: leads.length, total: leadTotal })}
                        </span>
                        {leadHasMore ? (
                          <Button
                            variant="outline"
                            size="sm"
                            className="h-6 px-2 text-[11px]"
                            disabled={leadLoading}
                            onClick={() => void loadMoreLeads()}
                          >
                            {t("Load more")}
                            <ChevronRightIcon className="size-3" />
                          </Button>
                        ) : null}
                      </div>
                    </div>
                  </div>
                ) : null}
              </div>
            );
          })}
          {groupTotal > 0 ? (
            <div className="flex flex-wrap items-center justify-between gap-2 border-t bg-muted/10 px-4 py-2 text-[11px] text-muted-foreground">
              <span className="tabular-nums">
                {t("Page {page} of {pages}", { page: groupPage, pages: groupPages })}
                {" · "}
                {t("{count} product groups", { count: groupTotal })}
              </span>
              <div className="flex items-center gap-1.5">
                <Button
                  variant="outline"
                  size="sm"
                  className="h-6 px-2 text-[11px]"
                  disabled={groupLoading || currentGroupOffset <= 0}
                  onClick={() => void goToGroupOffset(Math.max(0, currentGroupOffset - groupLimit))}
                >
                  {t("Previous")}
                </Button>
                <span className="min-w-10 text-center tabular-nums">
                  {groupPage} / {groupPages}
                </span>
                <Button
                  variant="outline"
                  size="sm"
                  className="h-6 px-2 text-[11px]"
                  disabled={groupLoading || !summary.lead_group_has_more}
                  onClick={() => void goToGroupOffset(currentGroupOffset + groupLimit)}
                >
                  {t("Next")}
                </Button>
              </div>
            </div>
          ) : null}
        </div>
      </Card>
    </div>
  );
}
