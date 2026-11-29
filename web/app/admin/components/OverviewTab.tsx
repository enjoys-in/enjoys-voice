"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { Activity, Phone, CheckCircle2, PhoneMissed, Clock, DollarSign, Radio } from "lucide-react";
import {
  ResponsiveContainer,
  AreaChart,
  Area,
  BarChart,
  Bar,
  XAxis,
  YAxis,
  CartesianGrid,
  Tooltip,
  Legend,
  Cell,
} from "recharts";
import { Skeleton } from "@/components/ui/skeleton";
import {
  MetricCard,
  PageHeader,
  SectionCard,
  SegmentedTabs,
  StatusBadge,
} from "../../components/ui/saas-kit";
import type { UserResponse, HealthResponse } from "../../lib/api";
import type { CallStats } from "../../lib/go-api";
import { useLiveMetrics } from "../../hooks/useLiveMetrics";
import type { CallRecord } from "../../types";

const RANGE_OPTIONS = ["7", "14", "30"] as const;

const STATUS_COLORS: Record<string, string> = {
  answered: "#10b981",
  ended: "#10b981",
  ringing: "#0ea5e9",
  voicemail: "#8b5cf6",
  missed: "#f59e0b",
  failed: "#ef4444",
  unreachable: "#ef4444",
};

const TOOLTIP_STYLE = {
  background: "var(--popover)",
  border: "1px solid var(--border)",
  borderRadius: 10,
  fontSize: 12,
  color: "var(--popover-foreground)",
} as const;

function formatUptime(seconds: number): string {
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  return h > 0 ? `${h}h ${m}m` : `${m}m`;
}

function formatDuration(seconds: number): string {
  if (!seconds || seconds <= 0) return "0s";
  const m = Math.floor(seconds / 60);
  const s = Math.round(seconds % 60);
  return m > 0 ? `${m}m ${s}s` : `${s}s`;
}

function ChartFrame({ className, children }: { className: string; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [ready, setReady] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const ro = new ResizeObserver(([entry]) => {
      if (entry.contentRect.width > 0 && entry.contentRect.height > 0) setReady(true);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return <div ref={ref} className={className}>{ready ? children : null}</div>;
}

export function OverviewTab({
  health,
  users,
  calls,
  loading,
  stats,
  statsDays,
  statsLoading,
  onRangeChange,
  isAdmin,
}: {
  health: HealthResponse | null;
  users: UserResponse[];
  calls: CallRecord[];
  loading: boolean;
  stats: CallStats | null;
  statsDays: number;
  statsLoading: boolean;
  onRangeChange: (days: number) => void;
  isAdmin: boolean;
}) {
  const { metrics: live, connected } = useLiveMetrics();

  if (loading) {
    return (
      <div className="space-y-6">
        <Skeleton className="h-9 w-48" />
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          {Array.from({ length: 4 }).map((_, i) => <Skeleton key={i} className="h-24 rounded-xl" />)}
        </div>
        <div className="grid gap-4 lg:grid-cols-3">
          <Skeleton className="h-72 rounded-xl lg:col-span-2" />
          <Skeleton className="h-72 rounded-xl" />
        </div>
      </div>
    );
  }

  const online = users.filter((u) => u.registered).length;
  const connRate = stats ? Math.round(stats.connectionRate * 100) : null;
  const abandonRate = stats ? Math.round(stats.abandonedRate * 100) : null;
  const avgCost = stats && stats.totalCalls > 0 ? stats.totalCost / stats.totalCalls : null;

  return (
    <div className="space-y-6">
      <PageHeader
        icon={Activity}
        title="Platform Telemetry"
        description="Real-time SIP channels, call throughput, and recent voice activity."
        badge={
          isAdmin ? (
            <StatusBadge
              label={connected ? "Live feed" : "Stream offline"}
              tone={connected ? "success" : "neutral"}
              dot
              pulse={connected}
            />
          ) : undefined
        }
        actions={
          <SegmentedTabs
            value={String(statsDays)}
            onChange={(v) => onRangeChange(Number(v))}
            options={RANGE_OPTIONS.map((d) => ({ value: d, label: `${d}d` }))}
          />
        }
      />

      {isAdmin && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <MetricCard
            label="Active Calls"
            value={live ? live.activeTotal : "-"}
            sub={live ? `${live.activeInbound} in · ${live.activeOutbound} out` : "in / out"}
            tone={live && live.activeTotal > 0 ? "success" : "neutral"}
            icon={Radio}
          />
          <MetricCard label="Max Concurrent" value={live ? live.maxConcurrent : "-"} sub="since start" />
          <MetricCard label="Peak Inbound" value={live ? live.peakInboundConcurrent : "-"} sub="concurrent channels" />
          <MetricCard
            label="Outbound CPS"
            value={live ? live.outboundCurrentCps : "-"}
            sub={live ? `peak ${live.outboundPeakCps}/s` : "calls / sec"}
          />
        </div>
      )}

      <div className="grid grid-cols-2 gap-3 lg:grid-cols-3">
        <MetricCard
          label={`Calls (${statsDays}d)`}
          value={stats ? stats.totalCalls.toLocaleString() : "-"}
          sub={`${stats?.inbound ?? 0} in · ${stats?.outbound ?? 0} out`}
          icon={Phone}
        />
        <MetricCard
          label="Connection Rate"
          value={connRate !== null ? `${connRate}%` : "-"}
          sub="answered / total"
          tone={connRate !== null && connRate >= 50 ? "success" : connRate !== null ? "warning" : "neutral"}
          icon={CheckCircle2}
        />
        <MetricCard
          label="Abandoned"
          value={abandonRate !== null ? `${abandonRate}%` : "-"}
          sub="missed + failed"
          tone={abandonRate !== null && abandonRate > 30 ? "danger" : "neutral"}
          icon={PhoneMissed}
        />
        <MetricCard label="Avg Duration" value={stats ? formatDuration(stats.avgDuration) : "-"} sub="answered calls" icon={Clock} />
        <MetricCard
          label="Total Spend"
          value={stats ? `${stats.totalCost.toFixed(2)}${stats.currency ? ` ${stats.currency}` : ""}` : "-"}
          sub="billed this period"
          tone={stats && stats.totalCost > 0 ? "success" : "neutral"}
          icon={DollarSign}
        />
        <MetricCard
          label="Avg Cost / Call"
          value={avgCost !== null ? `${avgCost.toFixed(4)}${stats?.currency ? ` ${stats.currency}` : ""}` : "-"}
          sub="spend / total calls"
        />
      </div>

      <div className="grid gap-4 lg:grid-cols-3">
        <SectionCard title="Calls Over Time" className="lg:col-span-2">
          {statsLoading ? (
            <Skeleton className="h-64 w-full rounded-lg" />
          ) : stats && (stats.series?.length ?? 0) > 0 ? (
            <ChartFrame className="h-64 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <AreaChart
                  data={stats.series.map((b) => ({ date: b.date.slice(5), Inbound: b.inbound, Outbound: b.outbound }))}
                  margin={{ top: 8, right: 8, left: -16, bottom: 0 }}
                >
                  <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" vertical={false} />
                  <XAxis dataKey="date" tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} />
                  <YAxis allowDecimals={false} tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} width={32} />
                  <Tooltip contentStyle={TOOLTIP_STYLE} />
                  <Legend wrapperStyle={{ fontSize: 12 }} />
                  <Area type="monotone" dataKey="Inbound" stroke="#6366f1" fill="#6366f1" fillOpacity={0.22} strokeWidth={2} />
                  <Area type="monotone" dataKey="Outbound" stroke="#10b981" fill="#10b981" fillOpacity={0.22} strokeWidth={2} />
                </AreaChart>
              </ResponsiveContainer>
            </ChartFrame>
          ) : (
            <div className="flex h-64 items-center justify-center text-sm text-muted-foreground">No calls in this range</div>
          )}
        </SectionCard>

        <SectionCard title="Status Breakdown">
          {statsLoading ? (
            <Skeleton className="h-64 w-full rounded-lg" />
          ) : stats && (stats.statusBreakdown?.length ?? 0) > 0 ? (
            <ChartFrame className="h-64 w-full">
              <ResponsiveContainer width="100%" height="100%">
                <BarChart
                  data={stats.statusBreakdown.map((d) => ({ status: d.status, count: d.count }))}
                  layout="vertical"
                  margin={{ top: 4, right: 12, left: 8, bottom: 0 }}
                >
                  <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" horizontal={false} />
                  <XAxis type="number" allowDecimals={false} tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} />
                  <YAxis type="category" dataKey="status" tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} width={78} />
                  <Tooltip contentStyle={TOOLTIP_STYLE} cursor={{ fill: "var(--accent)", opacity: 0.25 }} />
                  <Bar dataKey="count" radius={[0, 4, 4, 0]}>
                    {stats.statusBreakdown.map((r) => (
                      <Cell key={r.status} fill={STATUS_COLORS[r.status] ?? "#64748b"} />
                    ))}
                  </Bar>
                </BarChart>
              </ResponsiveContainer>
            </ChartFrame>
          ) : (
            <div className="flex h-64 items-center justify-center text-sm text-muted-foreground">No data</div>
          )}
        </SectionCard>
      </div>

      {stats && stats.totalCost > 0 && (
        <SectionCard title={`Spend Over Time${stats.currency ? ` (${stats.currency})` : ""}`}>
          <ChartFrame className="h-52 w-full">
            <ResponsiveContainer width="100%" height="100%">
              <AreaChart
                data={(stats.series ?? []).map((b) => ({ date: b.date.slice(5), Spend: Number(b.cost.toFixed(4)) }))}
                margin={{ top: 8, right: 8, left: -16, bottom: 0 }}
              >
                <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" vertical={false} />
                <XAxis dataKey="date" tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} />
                <YAxis tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} width={44} />
                <Tooltip contentStyle={TOOLTIP_STYLE} />
                <Area type="monotone" dataKey="Spend" stroke="#10b981" fill="#10b981" fillOpacity={0.22} strokeWidth={2} />
              </AreaChart>
            </ResponsiveContainer>
          </ChartFrame>
        </SectionCard>
      )}

      <div className="grid gap-4 lg:grid-cols-2">
        {isAdmin && (
          <SectionCard title="Engine Health">
            <div className="space-y-2 text-sm">
              {[
                ["Status", health?.status === "ok" ? "Online" : "Offline"],
                ["SIP Connected", health?.sipConnected ? "Yes" : "No"],
                ["IVR Runtime", health?.ivrActive ? "Active" : "Inactive"],
                ["Trunk Enabled", health?.trunkEnabled ? "Yes" : "No"],
                ["Users Online", `${online} / ${users.length}`],
                ["Uptime", health ? formatUptime(health.uptime) : "-"],
              ].map(([k, v]) => (
                <div key={k} className="flex items-center justify-between border-b border-border/30 pb-1.5 last:border-0 last:pb-0">
                  <span className="text-muted-foreground">{k}</span>
                  <span className="font-medium">{v}</span>
                </div>
              ))}
            </div>
          </SectionCard>
        )}

        <SectionCard title="Recent Calls">
          <div className="space-y-2 text-sm">
            {calls.slice(0, 5).map((c) => (
              <div key={c.id} className="flex items-center justify-between gap-2 border-b border-border/30 pb-1.5 last:border-0 last:pb-0">
                <span className="truncate font-mono text-xs text-muted-foreground">
                  {c.from} → {c.to}
                </span>
                <StatusBadge label={c.status} tone={c.status === "answered" ? "success" : "neutral"} />
              </div>
            ))}
            {calls.length === 0 && <p className="text-xs text-muted-foreground">No calls yet</p>}
          </div>
        </SectionCard>
      </div>
    </div>
  );
}
