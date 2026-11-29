"use client";

import { useEffect, useMemo, useState } from "react";
import {
  Plus,
  Phone,
  Trash2,
  Pencil,
  PhoneIncoming,
  Search,
  Workflow,
  CheckCircle2,
  Layers,
  Sparkles,
} from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from "@/components/ui/dialog";
import {
  ConfirmDialog,
  FormField,
  MetricCard,
  PageHeader,
  SegmentedTabs,
  StatusBadge,
} from "@/app/components/ui/saas-kit";
import { EmptyState } from "@/app/components/ui/EmptyState";
import { cn } from "@/lib/utils";
import { ivrApi } from "../ivr.api";
import { IVR_TEMPLATES, type IvrTemplateId } from "../ivr.templates";
import type { IvrFlowSummary } from "../ivr.types";

function isProtectedFlow(f: IvrFlowSummary): boolean {
  return f.id === "demo-ivr-5000" || f.extension === "5000";
}

export function FlowList({
  onOpen,
  onCreate,
  canEdit = true,
}: {
  onOpen: (id: string) => void;
  onCreate: (name: string, extension: string, templateId: IvrTemplateId) => void;
  canEdit?: boolean;
}) {
  const [flows, setFlows] = useState<IvrFlowSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [query, setQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<"all" | "live" | "paused">("all");
  const [showCreate, setShowCreate] = useState(false);
  const [name, setName] = useState("");
  const [extension, setExtension] = useState("");
  const [templateId, setTemplateId] = useState<IvrTemplateId>("receptionist");
  const [toDelete, setToDelete] = useState<IvrFlowSummary | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = async () => {
    setLoading(true);
    try {
      setFlows(await ivrApi.listFlows());
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return flows.filter((f) => {
      if (statusFilter === "live" && !f.enabled) return false;
      if (statusFilter === "paused" && f.enabled) return false;
      if (!q) return true;
      return f.name.toLowerCase().includes(q) || f.extension.toLowerCase().includes(q);
    });
  }, [flows, query, statusFilter]);

  const activeCount = flows.filter((f) => f.enabled).length;
  const totalBlocks = flows.reduce((acc, f) => acc + f.nodeCount, 0);

  const openNewWithTemplate = (tpl: IvrTemplateId = "receptionist") => {
    setTemplateId(tpl);
    setShowCreate(true);
  };

  const handleCreate = () => {
    if (!name.trim() || !extension.trim()) return;
    onCreate(name.trim(), extension.trim(), templateId);
    setShowCreate(false);
    setName("");
    setExtension("");
  };

  const confirmDelete = async () => {
    if (!toDelete) return;
    setDeleting(true);
    try {
      await ivrApi.deleteFlow(toDelete.id);
      setToDelete(null);
      await load();
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="mx-auto max-w-6xl space-y-6 p-4 sm:p-6">
      <PageHeader
        icon={Workflow}
        title="IVR Menu Studio"
        description="Build interactive voice menus, DTMF branches, schedules, and AI call handoffs."
        actions={
          canEdit && (
            <Button onClick={() => openNewWithTemplate("receptionist")}>
              <Plus className="h-4 w-4" /> Create IVR Menu
            </Button>
          )
        }
      />

      {/* KPI overview */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <MetricCard label="Total IVR Flows" value={flows.length} icon={Workflow} />
        <MetricCard label="Live Menus" value={activeCount} icon={CheckCircle2} tone="success" />
        <MetricCard label="Mapped DIDs" value={new Set(flows.map((f) => f.extension)).size} icon={Phone} tone="info" />
        <MetricCard label="Total Blocks" value={totalBlocks} icon={Layers} />
      </div>

      {/* Quick-start template strip */}
      {canEdit && (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
          {IVR_TEMPLATES.map((tpl) => (
            <button
              key={tpl.id}
              type="button"
              onClick={() => openNewWithTemplate(tpl.id)}
              className="group flex flex-col justify-between rounded-xl border border-border/60 bg-card/50 p-3.5 text-left transition-all hover:border-primary/40 hover:bg-card"
            >
              <div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-sm font-semibold group-hover:text-primary">{tpl.title}</span>
                  <Sparkles className="h-3.5 w-3.5 text-primary/70" />
                </div>
                <p className="mt-1 text-xs leading-relaxed text-muted-foreground">{tpl.description}</p>
              </div>
              <div className="mt-3 flex flex-wrap gap-1">
                {tpl.tags.map((t) => (
                  <span key={t} className="rounded-md bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                    {t}
                  </span>
                ))}
              </div>
            </button>
          ))}
        </div>
      )}

      {/* Search & filter bar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="relative w-full sm:w-72">
          <Search className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            placeholder="Search by flow name or DID…"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className="pl-9"
          />
        </div>
        <SegmentedTabs
          value={statusFilter}
          onChange={setStatusFilter}
          options={[
            { value: "all", label: "All", count: flows.length },
            { value: "live", label: "Live", count: activeCount },
            { value: "paused", label: "Paused", count: flows.length - activeCount },
          ]}
        />
      </div>

      {/* Flow cards */}
      {loading ? (
        <p className="py-10 text-center text-sm text-muted-foreground">Loading IVR flows…</p>
      ) : filtered.length === 0 ? (
        <EmptyState
          icon={<PhoneIncoming className="h-5 w-5" />}
          title={flows.length === 0 ? "No IVR menus created yet" : "No matching IVR flows"}
          description={
            flows.length === 0
              ? "Start from a receptionist, schedule, or AI template in seconds."
              : "Try clearing your search or status filter."
          }
          action={
            canEdit && flows.length === 0 && (
              <Button onClick={() => openNewWithTemplate("receptionist")}>
                <Plus className="h-4 w-4" /> Create first IVR
              </Button>
            )
          }
        />
      ) : (
        <div className="grid gap-3 md:grid-cols-2">
          {filtered.map((f) => (
            <Card key={f.id} className="group border-border/60 bg-card/70 transition-all hover:border-primary/40">
              <CardContent className="flex items-center justify-between gap-4 p-4">
                <button type="button" className="min-w-0 flex-1 text-left" onClick={() => onOpen(f.id)}>
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="truncate text-sm font-semibold">{f.name}</span>
                    <StatusBadge
                      label={f.enabled ? "Live" : "Paused"}
                      tone={f.enabled ? "success" : "neutral"}
                      dot={f.enabled}
                    />
                    {isProtectedFlow(f) && <StatusBadge label="Demo" tone="info" />}
                  </div>
                  <div className="mt-2 flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
                    <span className="inline-flex items-center gap-1 rounded bg-muted/70 px-1.5 py-0.5 font-mono text-[11px] text-foreground">
                      <Phone className="h-3 w-3 text-primary" /> {f.extension}
                    </span>
                    <span>{f.nodeCount} blocks</span>
                    {f.updatedAt && (
                      <span>Updated {new Date(f.updatedAt).toLocaleDateString()}</span>
                    )}
                  </div>
                </button>
                <div className="flex shrink-0 items-center gap-1">
                  <Button variant="outline" size="sm" onClick={() => onOpen(f.id)}>
                    <Pencil className="h-3.5 w-3.5" /> Open
                  </Button>
                  {canEdit && !isProtectedFlow(f) && (
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      className="text-muted-foreground hover:text-destructive"
                      onClick={() => setToDelete(f)}
                      title="Delete flow"
                    >
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  )}
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      {/* Create dialog with template picker */}
      <Dialog open={showCreate} onOpenChange={setShowCreate}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Create IVR Menu</DialogTitle>
            <DialogDescription>Choose a starter layout and assign its entry extension.</DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-1">
            <div className="grid grid-cols-2 gap-3">
              <FormField label="Menu name">
                <Input
                  value={name}
                  placeholder="e.g. Main Reception"
                  onChange={(e) => setName(e.target.value)}
                  autoFocus
                />
              </FormField>
              <FormField label="Entry extension (DID)">
                <Input
                  value={extension}
                  placeholder="e.g. 6000"
                  className="font-mono"
                  onChange={(e) => setExtension(e.target.value)}
                  onKeyDown={(e) => e.key === "Enter" && handleCreate()}
                />
              </FormField>
            </div>

            <div className="space-y-1.5">
              <p className="text-xs font-medium text-muted-foreground">Starter template</p>
              <div className="grid gap-2 sm:grid-cols-2">
                {IVR_TEMPLATES.map((tpl) => {
                  const selected = tpl.id === templateId;
                  return (
                    <button
                      key={tpl.id}
                      type="button"
                      onClick={() => setTemplateId(tpl.id)}
                      className={cn(
                        "rounded-xl border p-3 text-left transition-all",
                        selected
                          ? "border-primary bg-primary/10 ring-1 ring-primary/40"
                          : "border-border/60 bg-card hover:border-border",
                      )}
                    >
                      <p className="text-xs font-semibold">{tpl.title}</p>
                      <p className="mt-0.5 text-[11px] leading-snug text-muted-foreground">{tpl.description}</p>
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setShowCreate(false)}>Cancel</Button>
            <Button onClick={handleCreate} disabled={!name.trim() || !extension.trim()}>
              Open in Builder
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={!!toDelete}
        title="Delete IVR flow?"
        description={toDelete ? `Remove "${toDelete.name}" (ext ${toDelete.extension}) permanently?` : ""}
        busy={deleting}
        onCancel={() => setToDelete(null)}
        onConfirm={() => void confirmDelete()}
      />
    </div>
  );
}
