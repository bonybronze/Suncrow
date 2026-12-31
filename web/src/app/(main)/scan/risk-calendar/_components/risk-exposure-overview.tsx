"use client";

import * as React from "react";

import Link from "next/link";

import {
  BugIcon,
  ChevronDownIcon,
  ChevronUpIcon,
  ExternalLinkIcon,
  RadarIcon,
  ServerIcon,
  ShieldAlertIcon,
} from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { RiskExposureOverview as RiskExposureOverviewData, RiskLead } from "@/lib/types";

const LEAD_PAGE_SIZE = 50;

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

function OverviewMetric({
  label,
  value,
  sub,
  icon: Icon,
  tone,
}: {
  label: string;
  value: string;
  sub: string;
  icon: React.ComponentType<{ className?: string }>;
  tone?: string;
}) {
  return (
    <Card className="gap-1.5 p-3">
      <div className="flex items-center justify-between gap-2">
        <span className="truncate text-[11px] text-muted-foreground">{label}</span>
        <Icon className={`size-3.5 shrink-0 ${tone ?? "text-muted-foreground"}`} />
      </div>
      <div className="text-xl font-semibold tabular-nums">{value}</div>
      <div className="truncate text-[11px] text-muted-foreground">{sub}</div>
    </Card>
  );
}

export function RiskExposureOverview({
  companyId,
  refreshKey,
}: {
  companyId: number | null;
  refreshKey?: string | number;
}) {
  const [data, setData] = React.useState<RiskExposureOverviewData | null>(null);
  const [error, setError] = React.useState("");
  const [loading, setLoading] = React.useState(true);
  const [selectedKey, setSelectedKey] = React.useState("");
  const [leads, setLeads] = React.useState<RiskLead[]>([]);
  const [leadTotal, setLeadTotal] = React.useState(0);
  const [leadHasMore, setLeadHasMore] = React.useState(false);
  const [leadLoading, setLeadLoading] = React.useState(false);
  const [leadError, setLeadError] = React.useState("");
  const leadRequestSeq = React.useRef(0);

  React.useEffect(() => {
    void refreshKey;
    let cancelled = false;
    leadRequestSeq.current += 1;
    setSelectedKey("");
    setLeads([]);
    setLeadTotal(0);
    setLeadHasMore(false);
    setLeadError("");
    setLoading(true);
    api
      .riskExposureOverview(companyId)
      .then((next) => {
        if (cancelled) return;
        setData(next);
        setError("");
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [companyId, refreshKey]);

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

  if (!data) {
    if (error && !loading) {
      return (
        <Card className="border-rose-500/30 bg-rose-500/5 p-3 text-xs text-rose-500">
          {t("Failed to load exposure overview")}: {error}
        </Card>
      );
    }
    return (
      <div className="grid grid-cols-2 gap-3 xl:grid-cols-4">
        {[0, 1, 2, 3].map((item) => (
          <Skeleton key={item} className="h-[76px] rounded-xl" />
        ))}
      </div>
    );
  }

  const { coverage, summary } = data;
  const overdueTotal = summary.overdue_kev.confirmed_cves + summary.overdue_kev.lead_cves;
  const hasExposure = summary.confirmed.rows > 0 || summary.leads.rows > 0;

  return (
    <div className="flex flex-col gap-3">
      <div className="grid grid-cols-2 gap-3 xl:grid-cols-4">
        <OverviewMetric
          label={t("Confirmed affected CVEs")}
          value={String(summary.confirmed.cves)}
          sub={t("{count} assets · {rows} matches", { count: summary.confirmed.assets, rows: summary.confirmed.rows })}
          icon={BugIcon}
          tone="text-rose-500"
        />
        <OverviewMetric
          label={t("Version to verify (assets)")}
          value={String(summary.leads.assets)}
          sub={t("{count} CVEs · {rows} product leads", { count: summary.leads.cves, rows: summary.leads.rows })}
          icon={ShieldAlertIcon}
          tone="text-amber-500"
        />
        <OverviewMetric
          label={t("Overdue KEV in scope")}
          value={String(overdueTotal)}
          sub={t("confirmed {confirmed} · to verify {lead}", {
            confirmed: summary.overdue_kev.confirmed_cves,
            lead: summary.overdue_kev.lead_cves,
          })}
          icon={RadarIcon}
          tone="text-rose-500"
        />
        <OverviewMetric
          label={t("Processed matches")}
          value={String(summary.processed_matches)}
          sub={t("{count} linked findings", { count: summary.linked_finding_matches })}
          icon={ServerIcon}
        />
      </div>

      <Card className="gap-2 p-3">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
          <span className="font-medium text-foreground">{t("Coverage facts")}</span>
          <span>
            {t("External assets {external} · with technologies {tech} · with structured version/CPE {structured}", {
              external: coverage.external_assets,
              tech: coverage.with_technologies,
              structured: coverage.with_structured,
            })}
          </span>
          <span>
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
          </span>
        </div>

        {!hasExposure ? (
          <div className="rounded-md border border-dashed border-border/70 bg-muted/20 px-3 py-2 text-xs text-muted-foreground">
            {t(
              "No determinable exposure yet: rules cover {rules} CVEs but assets lack verifiable version evidence (parseable versions on {known} assets). Next step: collect version evidence for product-tagged assets.",
              { rules: coverage.rule_cves, known: coverage.with_known_version },
            )}
          </div>
        ) : null}

        {summary.lead_groups.length > 0 ? (
          <div className="flex flex-col gap-1.5">
            <div className="text-[11px] text-muted-foreground">
              {t("Product present, version unrecorded — needs verification, not a vulnerability conclusion")}
            </div>
            <div className="grid gap-1.5 md:grid-cols-2 2xl:grid-cols-3">
              {summary.lead_groups.map((group) => {
                const active = selectedKey === group.product_key;
                return (
                  <button
                    key={group.product_key}
                    type="button"
                    aria-expanded={active}
                    onClick={() => void toggleGroup(group.product_key)}
                    className={`flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border bg-background/40 px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-muted/40 ${
                      active ? "border-primary/60 ring-1 ring-primary/30" : "border-border/60"
                    }`}
                  >
                    <span className="font-medium">{group.product_name}</span>
                    <Badge variant="secondary" className="h-5 px-1.5 text-[10px] font-normal">
                      {t("{count} assets", { count: group.assets })}
                    </Badge>
                    <Badge variant="secondary" className="h-5 px-1.5 text-[10px] font-normal">
                      {t("{count} CVEs", { count: group.cves })}
                    </Badge>
                    {group.confirmed_presence_assets > 0 ? (
                      <Badge variant="outline" className="h-5 px-1.5 text-[10px] font-normal">
                        {t("{count} confirmed present", { count: group.confirmed_presence_assets })}
                      </Badge>
                    ) : null}
                    {group.oldest_first_seen ? (
                      <span className="ml-auto text-[10px] text-muted-foreground">
                        {t("Since {date}", { date: group.oldest_first_seen.slice(0, 10) })}
                      </span>
                    ) : null}
                    {active ? (
                      <ChevronUpIcon className="size-3.5 shrink-0 text-primary" />
                    ) : (
                      <ChevronDownIcon className="size-3.5 shrink-0 text-muted-foreground" />
                    )}
                  </button>
                );
              })}
            </div>
            {selectedKey ? (
              <div className="rounded-md border border-border/60 bg-background/60">
                <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2 text-[11px]">
                  <span className="font-medium">
                    {t("Version-to-verify leads")} · {selectedKey}
                  </span>
                  <span className="text-muted-foreground">{t("{count} total", { count: leadTotal })}</span>
                  <Button
                    variant="ghost"
                    size="sm"
                    className="ml-auto h-6 px-2 text-[11px]"
                    onClick={() => void toggleGroup(selectedKey)}
                  >
                    {t("Collapse")}
                  </Button>
                </div>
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
                  <div className="max-h-80 divide-y divide-border/50 overflow-y-auto overscroll-contain">
                    {leads.map((lead) => (
                      <div key={lead.id} className="flex min-w-0 items-start gap-2 px-3 py-2 text-[11px]">
                        <span className={`mt-1 size-2 shrink-0 rounded-full ${severityDot(lead.severity)}`} />
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <a
                              href={`https://nvd.nist.gov/vuln/detail/${encodeURIComponent(lead.cve_id)}`}
                              target="_blank"
                              rel="noreferrer"
                              className="inline-flex items-center gap-1 font-mono text-[10px] hover:text-primary"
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
                            {lead.kev_due_at ? (
                              <span className="text-[10px] text-amber-500">
                                {t("CISA due reference: {date}", { date: lead.kev_due_at.slice(5) })}
                              </span>
                            ) : null}
                          </div>
                          <div className="mt-0.5 line-clamp-1 text-muted-foreground">{lead.title}</div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-x-2 text-[10px] text-muted-foreground">
                            <Link
                              href={`/function/assets?plane=external&ref=${lead.asset_ref_id}`}
                              className="truncate font-mono text-foreground/80 hover:text-primary"
                            >
                              {lead.asset_name || lead.asset_url || `#${lead.asset_ref_id}`}
                            </Link>
                            {lead.company_name ? <span className="truncate">{lead.company_name}</span> : null}
                            {lead.first_seen ? (
                              <span className="ml-auto shrink-0">
                                {t("Since {date}", { date: lead.first_seen.slice(0, 10) })}
                              </span>
                            ) : null}
                          </div>
                        </div>
                      </div>
                    ))}
                  </div>
                ) : null}
                {!leadLoading && !leadError && leads.length === 0 ? (
                  <div className="px-3 py-3 text-center text-[11px] text-muted-foreground">
                    {t("No leads in this group")}
                  </div>
                ) : null}
                <div className="flex flex-wrap items-center gap-2 border-t px-3 py-2 text-[10px] text-muted-foreground">
                  <span>
                    {t(
                      "Next step: collect version evidence for these assets. Collection gaps from leads are not wired yet.",
                    )}
                  </span>
                  {leadHasMore ? (
                    <Button
                      variant="outline"
                      size="sm"
                      className="ml-auto h-6 px-2 text-[11px]"
                      disabled={leadLoading}
                      onClick={() => void loadMoreLeads()}
                    >
                      {t("Load more ({shown} of {total})", { shown: leads.length, total: leadTotal })}
                    </Button>
                  ) : null}
                </div>
              </div>
            ) : null}
          </div>
        ) : null}
      </Card>
    </div>
  );
}
