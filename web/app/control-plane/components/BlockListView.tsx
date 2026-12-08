"use client";

import { useEffect, useState } from "react";
import { Ban, Plus, Trash2, Loader2, UserX } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  ConfirmDialog,
  InfoBanner,
  SectionCard,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { goApi, type GoBlockedCaller } from "../../lib/go-api";

const PATTERN_RE = /^\+?\d{1,15}\*?$/;

function errMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function BlockListView() {
  const [entries, setEntries] = useState<GoBlockedCaller[] | null>(null);
  const [rejectAnonymous, setRejectAnonymous] = useState<boolean | null>(null);
  const [loadErr, setLoadErr] = useState("");
  const [actionErr, setActionErr] = useState("");
  const [pattern, setPattern] = useState("");
  const [note, setNote] = useState("");
  const [adding, setAdding] = useState(false);
  const [savingAnon, setSavingAnon] = useState(false);
  const [toDelete, setToDelete] = useState<GoBlockedCaller | null>(null);
  const [deleting, setDeleting] = useState(false);

  const load = async () => {
    try {
      const [list, settings] = await Promise.all([
        goApi.blockedCallers.list(),
        goApi.getSystemSettings(),
      ]);
      setEntries(list ?? []);
      setRejectAnonymous(!!settings.reject_anonymous);
      setLoadErr("");
    } catch (err) {
      setLoadErr(errMessage(err, "Couldn't load the block list."));
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const trimmed = pattern.trim();
  const patternErr = trimmed && !PATTERN_RE.test(trimmed) ? 'A number, or a prefix ending in "*"' : undefined;

  const handleAdd = async () => {
    if (!trimmed || patternErr || adding) return;
    setAdding(true);
    setActionErr("");
    try {
      await goApi.blockedCallers.create({ pattern: trimmed, note: note.trim() });
      setPattern("");
      setNote("");
      await load();
    } catch (err) {
      setActionErr(errMessage(err, "Couldn't add the pattern."));
    } finally {
      setAdding(false);
    }
  };

  const handleDelete = async () => {
    if (!toDelete) return;
    setDeleting(true);
    setActionErr("");
    try {
      await goApi.blockedCallers.remove(toDelete.id);
      setToDelete(null);
      await load();
    } catch (err) {
      setToDelete(null);
      setActionErr(errMessage(err, "Couldn't remove the pattern."));
    } finally {
      setDeleting(false);
    }
  };

  const toggleAnonymous = async (next: boolean) => {
    setSavingAnon(true);
    setActionErr("");
    setRejectAnonymous(next);
    try {
      const updated = await goApi.updateSystemSettings({ reject_anonymous: next });
      setRejectAnonymous(!!updated.reject_anonymous);
    } catch (err) {
      setRejectAnonymous(!next);
      setActionErr(errMessage(err, "Couldn't update the setting."));
    } finally {
      setSavingAnon(false);
    }
  };

  if (loadErr && entries === null) {
    return <InfoBanner tone="danger">{loadErr}</InfoBanner>;
  }

  return (
    <div className="space-y-4">
      {actionErr && <InfoBanner tone="danger">{actionErr}</InfoBanner>}

      <SectionCard title="Anonymous callers" icon={UserX}>
        {rejectAnonymous === null ? (
          <Skeleton className="h-10 w-full" />
        ) : (
          <ToggleRow
            label="Reject anonymous callers"
            hint="Callers who withhold their number are turned away company-wide."
            checked={rejectAnonymous}
            disabled={savingAnon}
            onChange={(v) => void toggleAnonymous(v)}
          />
        )}
      </SectionCard>

      <SectionCard
        title="Blocked callers"
        icon={Ban}
        description="Matching callers are turned away company-wide, before any routing rule."
      >
        <div className="space-y-4">
          <form
            className="flex flex-wrap items-start gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              void handleAdd();
            }}
          >
            <div className="w-56">
              <Input
                value={pattern}
                maxLength={20}
                placeholder="+15551234567 or 1900*"
                className="font-mono"
                onChange={(e) => setPattern(e.target.value)}
              />
              {patternErr && <p className="mt-1 text-[11px] text-destructive">{patternErr}</p>}
            </div>
            <Input
              value={note}
              maxLength={200}
              placeholder="Note (optional)"
              className="min-w-40 flex-1"
              onChange={(e) => setNote(e.target.value)}
            />
            <Button type="submit" disabled={!trimmed || !!patternErr || adding}>
              {adding ? <Loader2 className="h-4 w-4 animate-spin" /> : <Plus className="h-4 w-4" />}
              Block
            </Button>
          </form>

          {entries === null ? (
            <div className="space-y-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : entries.length === 0 ? (
            <p className="py-4 text-center text-sm text-muted-foreground">No blocked callers.</p>
          ) : (
            <div className="divide-y divide-border/40 rounded-lg border border-border/50">
              {entries.map((b) => (
                <div key={b.id} className="flex items-center gap-3 px-3 py-2">
                  <span className="min-w-36 font-mono text-sm">{b.pattern}</span>
                  <span className="flex-1 truncate text-xs text-muted-foreground">{b.note}</span>
                  <span className="hidden text-[11px] text-muted-foreground sm:inline">
                    {b.createdBy ? `${b.createdBy} · ` : ""}
                    {b.createdAt ? new Date(b.createdAt).toLocaleDateString() : ""}
                  </span>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    className="text-muted-foreground hover:text-destructive"
                    onClick={() => setToDelete(b)}
                    aria-label="Remove pattern"
                  >
                    <Trash2 className="h-4 w-4" />
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>
      </SectionCard>

      <ConfirmDialog
        open={!!toDelete}
        title={`Unblock ${toDelete?.pattern ?? ""}?`}
        description="Matching callers will be able to reach the company again."
        confirmLabel="Unblock"
        busy={deleting}
        onCancel={() => setToDelete(null)}
        onConfirm={() => void handleDelete()}
      />
    </div>
  );
}
