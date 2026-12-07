"use client";

import { useEffect, useState } from "react";
import { Palette, Shield, Settings, Save, RotateCcw, Check } from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import {
  FormField,
  InfoBanner,
  PageHeader,
  SectionCard,
  ToggleRow,
} from "../../components/ui/saas-kit";
import { goApi, type SystemSettings as SystemSettingsT } from "../../lib/go-api";

let cachedSystemSettings: SystemSettingsT | null = null;

export function CustomizationTab() {
  const [baseline, setBaseline] = useState<SystemSettingsT | null>(cachedSystemSettings);
  const [form, setForm] = useState<SystemSettingsT | null>(cachedSystemSettings);
  const [loadErr, setLoadErr] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    if (cachedSystemSettings) return;
    goApi
      .getSystemSettings()
      .then((s) => {
        cachedSystemSettings = s;
        setBaseline(s);
        setForm(s);
      })
      .catch(() => setLoadErr(true));
  }, []);

  const patch = (updates: Partial<SystemSettingsT>) =>
    setForm((f) => (f ? { ...f, ...updates } : f));

  const dirty = !!form && !!baseline && JSON.stringify(form) !== JSON.stringify(baseline);

  const handleSave = async () => {
    if (!form || !baseline || !dirty || saving) return;
    setSaving(true);
    setSaved(false);
    const changes = Object.fromEntries(
      Object.entries(form).filter(([k, v]) => baseline[k as keyof SystemSettingsT] !== v),
    ) as Partial<SystemSettingsT>;
    try {
      const updated = await goApi.updateSystemSettings(changes);
      cachedSystemSettings = updated;
      setBaseline(updated);
      setForm(updated);
      setSaved(true);
      setTimeout(() => setSaved(false), 2000);
    } finally {
      setSaving(false);
    }
  };

  if (loadErr) {
    return (
      <div className="space-y-4">
        <PageHeader icon={Palette} title="Customization" />
        <InfoBanner tone="danger">
          Couldn&apos;t load workspace settings. Check the API connection and try again.
        </InfoBanner>
      </div>
    );
  }

  if (!form) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-9 w-52" />
        <Skeleton className="h-20 rounded-xl" />
        <Skeleton className="h-56 rounded-xl" />
      </div>
    );
  }

  const accent = form.accent_color || "#6366f1";

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Palette}
        title="White-Label Customization"
        description="Brand the SaaS workspace and define default policies for new accounts."
        actions={
          <>
            {dirty && (
              <Button variant="ghost" size="sm" onClick={() => baseline && setForm(baseline)} disabled={saving}>
                <RotateCcw className="h-4 w-4" /> Reset
              </Button>
            )}
            <Button size="sm" onClick={() => void handleSave()} disabled={!dirty || saving}>
              {saved ? <Check className="h-4 w-4" /> : <Save className="h-4 w-4" />}
              {saved ? "Saved" : saving ? "Saving…" : "Save changes"}
            </Button>
          </>
        }
      />

      <Card className="overflow-hidden border-border/60">
        <div className="h-1.5 w-full" style={{ background: accent }} />
        <CardContent className="flex items-center gap-3 p-4">
          <div
            className="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl text-base font-bold text-white"
            style={{ background: accent }}
          >
            {(form.brand_name || "E").trim().charAt(0).toUpperCase()}
          </div>
          <div className="min-w-0">
            <p className="truncate font-semibold">{form.brand_name || "Brand name"}</p>
            <p className="truncate text-xs text-muted-foreground">
              {form.brand_tagline || "Your tagline appears here"}
            </p>
          </div>
        </CardContent>
      </Card>

      <SectionCard title="Brand Identity" icon={Palette}>
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Brand name">
            <Input value={form.brand_name} maxLength={120} onChange={(e) => patch({ brand_name: e.target.value })} />
          </FormField>
          <FormField label="Tagline">
            <Input
              value={form.brand_tagline}
              maxLength={200}
              placeholder="Cloud telephony, simplified"
              onChange={(e) => patch({ brand_tagline: e.target.value })}
            />
          </FormField>
          <FormField label="Accent color">
            <div className="flex items-center gap-2">
              <input
                type="color"
                aria-label="Accent color"
                value={/^#[0-9a-fA-F]{6}$/.test(accent) ? accent : "#6366f1"}
                onChange={(e) => patch({ accent_color: e.target.value })}
                className="h-9 w-10 cursor-pointer rounded-md border border-border bg-transparent p-1"
              />
              <Input value={form.accent_color} maxLength={9} onChange={(e) => patch({ accent_color: e.target.value })} />
            </div>
          </FormField>
          <FormField label="Support email">
            <Input
              type="email"
              value={form.support_email}
              maxLength={200}
              placeholder="support@example.com"
              onChange={(e) => patch({ support_email: e.target.value })}
            />
          </FormField>
          <FormField label="Logo URL" className="sm:col-span-2">
            <Input
              value={form.logo_url}
              maxLength={500}
              placeholder="https://…/logo.svg"
              onChange={(e) => patch({ logo_url: e.target.value })}
            />
          </FormField>
        </div>
      </SectionCard>

      <SectionCard title="Default User Policies" icon={Shield}>
        <div className="space-y-1">
          <ToggleRow
            label="Call recording"
            hint="Record calls by default for new accounts."
            checked={form.default_recording}
            onChange={(v) => patch({ default_recording: v })}
          />
          <Separator className="opacity-40" />
          <ToggleRow
            label="Voicemail"
            hint="Enable voicemail by default for new accounts."
            checked={form.default_voicemail}
            onChange={(v) => patch({ default_voicemail: v })}
          />
          <Separator className="opacity-40" />
          <ToggleRow
            label="Allow Do Not Disturb"
            hint="Let users silence incoming calls from their settings."
            checked={form.allow_user_dnd}
            onChange={(v) => patch({ allow_user_dnd: v })}
          />
        </div>
      </SectionCard>

      <SectionCard title="Limits & Retention" icon={Settings}>
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Recording retention (days)">
            <Input
              type="number"
              min={0}
              value={form.recording_retention_days}
              onChange={(e) => patch({ recording_retention_days: Math.max(0, Number(e.target.value) || 0) })}
            />
          </FormField>
          <FormField label="Max concurrent calls" hint="0 = unlimited">
            <Input
              type="number"
              min={0}
              value={form.max_concurrent_calls}
              onChange={(e) => patch({ max_concurrent_calls: Math.max(0, Number(e.target.value) || 0) })}
            />
          </FormField>
        </div>
      </SectionCard>
    </div>
  );
}
