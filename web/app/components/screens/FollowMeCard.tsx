"use client";

import { useEffect, useState } from "react";
import { ArrowDown, ArrowUp, Loader2, Plus, Save, Route, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { FormField, InfoBanner, SectionCard, ToggleRow } from "../ui/saas-kit";
import { goApi, type GoFollowMe } from "../../lib/go-api";

const NUMBER_RE = /^(\d{4,7}|\+?\d{7,15})$/;
const MAX_NUMBERS = 5;

function errMessage(err: unknown, fallback: string): string {
  return err instanceof Error && err.message ? err.message : fallback;
}

export function FollowMeCard({ extension }: { extension: string }) {
  const [baseline, setBaseline] = useState<GoFollowMe | null>(null);
  const [enabled, setEnabled] = useState(false);
  const [numbers, setNumbers] = useState<string[]>([]);
  const [ringSecs, setRingSecs] = useState(0);
  const [newNumber, setNewNumber] = useState("");
  const [loadErr, setLoadErr] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);

  const apply = (fm: GoFollowMe) => {
    setBaseline(fm);
    setEnabled(!!fm.enabled);
    setNumbers(fm.numbers ?? []);
    setRingSecs(fm.ringSecs ?? 0);
  };

  useEffect(() => {
    if (!extension) return;
    let active = true;
    goApi.followMe
      .get(extension)
      .then((fm) => active && apply(fm))
      .catch((err) => active && setLoadErr(errMessage(err, "Couldn't load follow-me.")));
    return () => {
      active = false;
    };
  }, [extension]);

  const candidate = newNumber.trim();
  const numberErr = !candidate
    ? undefined
    : !NUMBER_RE.test(candidate)
      ? "4-7 digit extension or 7-15 digit phone number"
      : candidate === extension
        ? "Can't include your own extension"
        : numbers.includes(candidate)
          ? "Already in the list"
          : undefined;

  const addNumber = () => {
    if (!candidate || numberErr || numbers.length >= MAX_NUMBERS) return;
    setNumbers([...numbers, candidate]);
    setNewNumber("");
    setSaved(false);
  };
  const moveNumber = (i: number, dir: -1 | 1) => {
    const j = i + dir;
    if (j < 0 || j >= numbers.length) return;
    const next = [...numbers];
    [next[i], next[j]] = [next[j], next[i]];
    setNumbers(next);
    setSaved(false);
  };
  const removeNumber = (i: number) => {
    setNumbers(numbers.filter((_, idx) => idx !== i));
    setSaved(false);
  };

  const ringErr = ringSecs !== 0 && (ringSecs < 5 || ringSecs > 60) ? "0 or 5-60" : undefined;
  const enableErr = enabled && numbers.length === 0 ? "Add at least one number to turn follow-me on." : "";
  const dirty =
    !!baseline &&
    (enabled !== !!baseline.enabled ||
      ringSecs !== (baseline.ringSecs ?? 0) ||
      numbers.join(",") !== (baseline.numbers ?? []).join(","));
  const valid = !ringErr && !enableErr;

  const handleSave = async () => {
    if (!dirty || !valid || saving) return;
    setSaving(true);
    setError("");
    setSaved(false);
    try {
      apply(await goApi.followMe.save(extension, { enabled, numbers, ringSecs }));
      setSaved(true);
      setTimeout(() => setSaved(false), 2000);
    } catch (err) {
      setError(errMessage(err, "Couldn't save follow-me."));
    } finally {
      setSaving(false);
    }
  };

  return (
    <SectionCard
      title="Follow-me"
      icon={Route}
      description="When you don't answer or are offline, try these numbers one after another, then your voicemail."
    >
      {loadErr && !baseline ? (
        <InfoBanner tone="danger">{loadErr}</InfoBanner>
      ) : !baseline ? (
        <Skeleton className="h-24 w-full" />
      ) : (
        <div className="space-y-4">
          <ToggleRow
            label="Enable follow-me"
            checked={enabled}
            onChange={(v) => {
              setEnabled(v);
              setSaved(false);
            }}
          />

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-foreground/80">Numbers, in order</span>
              <span className="text-[11px] text-muted-foreground">
                {numbers.length}/{MAX_NUMBERS}
              </span>
            </div>
            {numbers.length === 0 && <p className="text-xs text-muted-foreground">No numbers yet.</p>}
            {numbers.map((n, i) => (
              <div key={n} className="flex items-center gap-2 rounded-lg border border-border/50 px-2 py-1.5">
                <span className="w-5 text-center font-mono text-xs text-muted-foreground">{i + 1}</span>
                <span className="flex-1 font-mono text-sm">{n}</span>
                <Button variant="ghost" size="icon-sm" disabled={i === 0} onClick={() => moveNumber(i, -1)} aria-label="Move up">
                  <ArrowUp className="h-3.5 w-3.5" />
                </Button>
                <Button variant="ghost" size="icon-sm" disabled={i === numbers.length - 1} onClick={() => moveNumber(i, 1)} aria-label="Move down">
                  <ArrowDown className="h-3.5 w-3.5" />
                </Button>
                <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-destructive" onClick={() => removeNumber(i)} aria-label="Remove number">
                  <X className="h-3.5 w-3.5" />
                </Button>
              </div>
            ))}
            {numbers.length < MAX_NUMBERS && (
              <div className="flex items-start gap-2">
                <div className="max-w-60 flex-1">
                  <Input
                    value={newNumber}
                    placeholder="Extension or phone number"
                    className="h-8 font-mono text-sm"
                    inputMode="tel"
                    onChange={(e) => setNewNumber(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        addNumber();
                      }
                    }}
                  />
                  {numberErr && <p className="mt-1 text-[11px] text-destructive">{numberErr}</p>}
                </div>
                <Button variant="outline" size="sm" onClick={addNumber} disabled={!candidate || !!numberErr}>
                  <Plus className="h-3.5 w-3.5" /> Add
                </Button>
              </div>
            )}
          </div>

          <FormField label="Ring each number for (s)" error={ringErr} hint="0 = 20s; else 5-60" className="max-w-60">
            <Input
              type="number"
              value={ringSecs}
              min={0}
              max={60}
              className="text-sm tabular-nums"
              onChange={(e) => {
                setRingSecs(Number(e.target.value));
                setSaved(false);
              }}
            />
          </FormField>

          {enableErr && <InfoBanner tone="warning">{enableErr}</InfoBanner>}
          {error && <InfoBanner tone="danger">{error}</InfoBanner>}

          <div className="flex items-center gap-3">
            <Button size="sm" onClick={() => void handleSave()} disabled={!dirty || !valid || saving}>
              {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : <Save className="h-4 w-4" />}
              Save follow-me
            </Button>
            {saved && <span className="text-xs text-success">Saved</span>}
          </div>
        </div>
      )}
    </SectionCard>
  );
}
