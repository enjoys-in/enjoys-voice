"use client";

import { useState, useEffect, useMemo } from "react";
import Link from "next/link";
import {
  Users,
  Phone,
  Activity,
  Settings,
  PhoneIncoming,
  LogOut,
  Palette,
  Receipt,
  ScrollText,
  Radio,
  Headphones,
  KeyRound,
  Link2,
  Clock,
  Voicemail,
  Waypoints,
  Webhook,
  Bot,
  Cloud,
  Presentation,
} from "lucide-react";
import { WorkspaceShell, type NavGroup } from "../components/layout/WorkspaceShell";
import { StatusBadge } from "../components/ui/saas-kit";
import { goApi, type CallStats, type HealthResponse, type UserResponse } from "../lib/go-api";
import { useBranding } from "../hooks/useBranding";
import { useAuthStore } from "../stores";
import { OverviewTab } from "./components/OverviewTab";
import { UsersTab } from "./components/UsersTab";
import { CallsTab } from "./components/CallsTab";
import { CustomizationTab } from "./components/CustomizationTab";
import { ConfigTab } from "./components/ConfigTab";
import { RatesTab } from "./components/RatesTab";
import { AuditTab } from "./components/AuditTab";
import { TrunksTab } from "./components/TrunksTab";
import { QueuesTab } from "./components/QueuesTab";
import { ConferencesTab } from "./components/ConferencesTab";
import { ApiKeysTab } from "./components/ApiKeysTab";
import { ConnectorsTab } from "./components/ConnectorsTab";
import { HoursTab } from "./components/HoursTab";
import { RoutingTab } from "./components/RoutingTab";
import { WebhooksTab } from "./components/WebhooksTab";
import { AiAgentsTab } from "./components/AiAgentsTab";
import { CloudTrunksTab } from "./components/CloudTrunksTab";
import { VoicemailScreen } from "../components/screens/VoicemailScreen";
import type { CallRecord } from "../types";

type Tab =
  | "overview"
  | "users"
  | "calls"
  | "voicemail"
  | "routing"
  | "customization"
  | "rates"
  | "trunks"
  | "cloudtrunks"
  | "queues"
  | "conferences"
  | "hours"
  | "apikeys"
  | "webhooks"
  | "aiagents"
  | "connectors"
  | "audit"
  | "config";

const USER_TABS = new Set<Tab>([
  "overview",
  "calls",
  "voicemail",
  "routing",
  "queues",
  "apikeys",
  "webhooks",
  "aiagents",
  "audit",
]);

export default function AdminPage() {
  const [tab, setTab] = useState<Tab>("overview");
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [users, setUsers] = useState<UserResponse[]>([]);
  const [calls, setCalls] = useState<CallRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [stats, setStats] = useState<CallStats | null>(null);
  const [statsDays, setStatsDays] = useState(7);
  const [statsLoading, setStatsLoading] = useState(true);
  const { brandName } = useBranding();
  const { user } = useAuthStore();
  const isAdmin = !!user?.isAdmin;
  const myExt = user?.extension ?? "";

  const loadData = async () => {
    setLoading(true);
    try {
      if (isAdmin) {
        const [h, u, c] = await Promise.all([goApi.getSystemHealth(), goApi.getDirectory(), goApi.getCalls()]);
        setHealth(h);
        setUsers(u);
        setCalls(c);
      } else {
        setCalls(await goApi.getCalls());
      }
    } catch (err) {
      console.error("Failed to load Control Plane data:", err);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadData();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAdmin]);

  useEffect(() => {
    let active = true;
    setStatsLoading(true);
    goApi
      .getStats(statsDays)
      .then((s) => active && setStats(s))
      .catch(() => {})
      .finally(() => active && setStatsLoading(false));
    return () => {
      active = false;
    };
  }, [statsDays]);

  const groups: NavGroup[] = useMemo(() => {
    const allow = (id: Tab) => isAdmin || USER_TABS.has(id);
    const raw: NavGroup[] = [
      {
        title: "Analytics & Logs",
        items: [
          { id: "overview", label: "Overview", icon: Activity },
          { id: "calls", label: "Call Logs", icon: Phone },
          { id: "voicemail", label: "Voicemail", icon: Voicemail },
          { id: "audit", label: "Activity", icon: ScrollText },
        ],
      },
      {
        title: "Voice & Routing",
        items: [
          { id: "ivr-link", label: "IVR Studio", icon: PhoneIncoming, href: "/control-plane/ivr" },
          { id: "routing", label: "Call Routing", icon: Waypoints },
          { id: "aiagents", label: "AI Agents", icon: Bot },
          { id: "queues", label: "Queues", icon: Headphones },
          { id: "conferences", label: "Conferences", icon: Presentation },
          { id: "hours", label: "Working Hours", icon: Clock },
          { id: "trunks", label: "Trunks", icon: Radio },
          { id: "cloudtrunks", label: "Cloud Trunks", icon: Cloud },
        ],
      },
      {
        title: "Platform & Billing",
        items: [
          { id: "users", label: "Users", icon: Users },
          { id: "rates", label: "Rates", icon: Receipt },
          { id: "apikeys", label: "API Keys", icon: KeyRound },
          { id: "webhooks", label: "Webhooks", icon: Webhook },
          { id: "connectors", label: "Connectors", icon: Link2 },
          { id: "customization", label: "Customization", icon: Palette },
          { id: "config", label: "Config", icon: Settings },
        ],
      },
    ];

    return raw
      .map((g) => ({
        ...g,
        items: g.items.filter((i) => i.href || allow(i.id as Tab)),
      }))
      .filter((g) => g.items.length > 0);
  }, [isAdmin]);

  const currentLabel =
    groups.flatMap((g) => g.items).find((i) => i.id === tab)?.label ?? "Control Plane";

  return (
    <WorkspaceShell
      groups={groups}
      activeId={tab}
      onSelect={(id) => {
        if (id === "ivr-link") return;
        const next = id as Tab;
        if (isAdmin || USER_TABS.has(next)) setTab(next);
      }}
      brandSubtitle="Control Plane"
      title={currentLabel}
      headerRight={
        <div className="flex items-center gap-2">
          <span className="hidden text-xs text-muted-foreground sm:inline">{brandName}</span>
          <StatusBadge label={isAdmin ? "Admin" : "Self-service"} tone={isAdmin ? "info" : "neutral"} />
        </div>
      }
      footer={
        <Link
          href="/"
          className="flex items-center gap-2 rounded-lg px-2.5 py-2 text-xs text-muted-foreground transition-colors hover:bg-sidebar-accent/50 hover:text-foreground"
        >
          <LogOut className="h-3.5 w-3.5" />
          Back to Workspace
        </Link>
      }
    >
      <div className="w-full p-4 sm:p-6">
        {tab === "overview" && (
          <OverviewTab
            health={health}
            users={users}
            calls={calls}
            loading={loading}
            stats={stats}
            statsDays={statsDays}
            statsLoading={statsLoading}
            onRangeChange={setStatsDays}
            isAdmin={isAdmin}
          />
        )}
        {tab === "users" && <UsersTab users={users} loading={loading} onRefresh={() => void loadData()} />}
        {tab === "calls" && <CallsTab calls={calls} loading={loading} />}
        {tab === "voicemail" && <VoicemailScreen />}
        {tab === "routing" && <RoutingTab users={users} />}
        {tab === "customization" && <CustomizationTab />}
        {tab === "rates" && <RatesTab />}
        {tab === "trunks" && <TrunksTab />}
        {tab === "cloudtrunks" && <CloudTrunksTab />}
        {tab === "queues" && <QueuesTab users={users} />}
        {tab === "conferences" && <ConferencesTab users={users} />}
        {tab === "hours" && <HoursTab users={users} />}
        {tab === "apikeys" && <ApiKeysTab />}
        {tab === "webhooks" && <WebhooksTab />}
        {tab === "aiagents" && <AiAgentsTab />}
        {tab === "connectors" && <ConnectorsTab />}
        {tab === "audit" && <AuditTab extension={isAdmin ? undefined : myExt} />}
        {tab === "config" && <ConfigTab />}
      </div>
    </WorkspaceShell>
  );
}
