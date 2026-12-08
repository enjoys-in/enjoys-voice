"use client";

import { useEffect, useState } from "react";
import { Users, RefreshCw, Route } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { PageHeader, SectionCard, StatusBadge, TableSkeleton } from "../../components/ui/saas-kit";
import { goApi, type RatePlan, type UserResponse } from "../../lib/go-api";
import { FollowMeCard } from "../../components/screens/FollowMeCard";

export function UsersTab({
  users,
  loading,
  onRefresh,
}: {
  users: UserResponse[];
  loading: boolean;
  onRefresh: () => void;
}) {
  const [plans, setPlans] = useState<RatePlan[] | null>(null);
  const [followMe, setFollowMe] = useState<UserResponse | null>(null);

  useEffect(() => {
    goApi.getRatePlans().then(setPlans).catch(() => setPlans([]));
  }, []);

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Users}
        title={`Extensions & Users (${users.length})`}
        description="Manage SIP registrations and per-extension rate plan overrides."
        actions={
          <Button size="sm" variant="outline" onClick={onRefresh}>
            <RefreshCw className="h-3.5 w-3.5" /> Refresh
          </Button>
        }
      />

      <SectionCard title="Directory" flush>
        <div className="grid grid-cols-[1fr_1fr_1fr_auto_180px_auto] gap-4 border-b border-border/50 px-4 py-2.5 text-xs font-medium text-muted-foreground">
          <span>Extension</span>
          <span>Name</span>
          <span>Username</span>
          <span>Status</span>
          <span>Rate plan</span>
          <span>Follow-me</span>
        </div>
        {loading ? (
          <TableSkeleton cols={6} />
        ) : (
          users.map((u) => (
            <div
              key={u.extension}
              className="grid grid-cols-[1fr_1fr_1fr_auto_180px_auto] items-center gap-4 border-b border-border/30 px-4 py-3 text-sm last:border-0"
            >
              <span className="font-mono font-medium">{u.extension}</span>
              <span className="truncate">{u.name}</span>
              <span className="truncate text-muted-foreground">{u.username}</span>
              <StatusBadge
                label={u.registered ? "Online" : "Offline"}
                tone={u.registered ? "success" : "neutral"}
                dot={u.registered}
              />
              <UserRatePlanSelect extension={u.extension} plans={plans} />
              <Button size="sm" variant="ghost" onClick={() => setFollowMe(u)}>
                <Route className="h-3.5 w-3.5" /> Edit
              </Button>
            </div>
          ))
        )}
      </SectionCard>

      <Dialog open={!!followMe} onOpenChange={(open) => !open && setFollowMe(null)}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>
              Follow-me · {followMe?.name} ({followMe?.extension})
            </DialogTitle>
          </DialogHeader>
          {followMe && <FollowMeCard extension={followMe.extension} />}
        </DialogContent>
      </Dialog>
    </div>
  );
}

function UserRatePlanSelect({ extension, plans }: { extension: string; plans: RatePlan[] | null }) {
  const [value, setValue] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    let active = true;
    goApi
      .getSettings(extension)
      .then((s) => active && setValue(s.rate_plan_id ? String(s.rate_plan_id) : "0"))
      .catch(() => active && setValue("0"));
    return () => {
      active = false;
    };
  }, [extension]);

  const handleChange = async (next: string | null) => {
    if (next === null) return;
    const prev = value;
    setValue(next);
    setSaving(true);
    try {
      await goApi.updateSettings(extension, { rate_plan_id: Number(next) });
    } catch {
      setValue(prev);
    } finally {
      setSaving(false);
    }
  };

  if (value === null || plans === null) return <Skeleton className="h-8 w-full" />;

  return (
    <Select value={value} onValueChange={handleChange} disabled={saving}>
      <SelectTrigger className="h-8 text-xs">
        <SelectValue placeholder="Default" />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="0">Default plan</SelectItem>
        {plans.map((p) => (
          <SelectItem key={p.id} value={String(p.id)}>
            {p.name} ({p.currency})
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
