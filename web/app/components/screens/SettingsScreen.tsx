"use client";

import { useEffect, useRef, useState } from "react";
import {
  LogOut,
  Shield,
  PhoneForwarded,
  Volume2,
  Music,
  Radio,
  Mic,
  Play,
  Square,
  Upload,
  Trash2,
  Phone,
  Globe,
  BellOff,
  Bell,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Badge } from "@/components/ui/badge";
import {
  ConfirmDialog,
  FormField,
  PageHeader,
  SectionCard,
  SegmentedTabs,
  ToggleRow,
} from "../ui/saas-kit";
import { PhoneInput } from "../ui/PhoneInput";
import { useAuthStore, useSettingsStore } from "../../stores";
import { useSettingsSync } from "../../hooks/useSettingsSync";
import { useSystemPolicies } from "../../hooks/useBranding";
import { getCachedSoundUrl, invalidateSoundCache, soundUrl } from "../../lib/sound-cache";
import { goApi, type GoSound } from "../../lib/go-api";
import { CallerIdPanel } from "./CallerIdPanel";
import { FollowMeCard } from "./FollowMeCard";
import { BalancePanel } from "./BalancePanel";
import { GithubIcon } from "../ui/GithubIcon";
import { APP_VERSION, REPO_URL } from "../../lib/app-meta";

type SoundEntry = { id: string; name: string; soundId?: number };

const CALLER_TUNES: SoundEntry[] = [
  { id: "caller_tune.wav", name: "Default Tune" },
  { id: "ringback.wav", name: "Classic Ringback" },
  { id: "none", name: "No Tune (silence)" },
];

const RINGTONES: SoundEntry[] = [
  { id: "ringtone.wav", name: "Default Ring" },
  { id: "ringback.wav", name: "Soft Ring" },
  { id: "busy_tone.wav", name: "Alert" },
];

function SoundPickerRow({
  label,
  icon: Icon,
  value,
  options,
  customOptions,
  playingId,
  busy,
  onChange,
  onPlay,
  onUpload,
  onDelete,
}: {
  label: string;
  icon: typeof Music;
  value: string;
  options: SoundEntry[];
  customOptions: SoundEntry[];
  playingId: string | null;
  busy: boolean;
  onChange: (val: string) => void;
  onPlay: () => void;
  onUpload: () => void;
  onDelete: () => void;
}) {
  const isCustom = customOptions.some((t) => t.id === value);
  return (
    <FormField
      label={label}
      action={<Icon className="h-3.5 w-3.5 text-muted-foreground" />}
    >
      <div className="flex items-center gap-1.5">
        <Select value={value} onValueChange={(v) => v && onChange(v)}>
          <SelectTrigger className="flex-1 bg-muted/40">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {[...options, ...customOptions].map((t) => (
              <SelectItem key={t.id} value={t.id}>
                {t.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Button size="icon" variant="outline" onClick={onPlay} disabled={value === "none"} title="Preview">
          {playingId === value ? <Square className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
        </Button>
        <Button size="icon" variant="outline" onClick={onUpload} disabled={busy} title="Upload custom audio">
          <Upload className="h-3.5 w-3.5" />
        </Button>
        {isCustom && (
          <Button size="icon" variant="outline" className="text-destructive" onClick={onDelete} disabled={busy} title="Delete custom audio">
            <Trash2 className="h-3.5 w-3.5" />
          </Button>
        )}
      </div>
    </FormField>
  );
}

export function SettingsScreen() {
  const { user, logout } = useAuthStore();
  const { settings, setSettings, setForwarding, addBlockedNumber, removeBlockedNumber, saveError } = useSettingsStore();
  const { saveSettings, saveForwarding, blockNumber, unblockNumber, savePstnForward } = useSettingsSync();
  const { allowUserDnd } = useSystemPolicies();
  const [playingId, setPlayingId] = useState<string | null>(null);
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const [customCallerTunes, setCustomCallerTunes] = useState<SoundEntry[]>([]);
  const [customRingtones, setCustomRingtones] = useState<SoundEntry[]>([]);
  const [uploadingTune, setUploadingTune] = useState(false);
  const [uploadError, setUploadError] = useState<string | null>(null);
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const [activeTab, setActiveTab] = useState<"general" | "call" | "pstn">("general");
  const setUser = useAuthStore((s) => s.setUser);
  const [accountName, setAccountName] = useState(user?.name ?? "");
  const [savingName, setSavingName] = useState(false);
  const [nameSaved, setNameSaved] = useState(false);

  useEffect(() => {
    setAccountName(user?.name ?? "");
  }, [user?.name]);

  useEffect(() => {
    const ext = user?.extension;
    if (!ext) return;
    let cancelled = false;
    goApi
      .getSounds(ext)
      .then((sounds) => {
        if (cancelled) return;
        const toEntry = (s: GoSound): SoundEntry => ({
          id: s.filename,
          name: s.original_name.replace(/\.[^.]+$/, ""),
          soundId: s.id,
        });
        setCustomCallerTunes(sounds.filter((s) => s.type === "caller_tune").map(toEntry));
        setCustomRingtones(sounds.filter((s) => s.type === "ringtone").map(toEntry));
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [user?.extension]);

  const handleSaveName = async () => {
    const next = accountName.trim();
    if (!next || next === user?.name || savingName) return;
    setSavingName(true);
    setNameSaved(false);
    try {
      const updated = await goApi.auth.updateName(next);
      setUser(updated);
      setNameSaved(true);
      setTimeout(() => setNameSaved(false), 2000);
    } catch {
      setAccountName(user?.name ?? "");
    } finally {
      setSavingName(false);
    }
  };

  const playPreview = async (file: string) => {
    audioRef.current?.pause();
    audioRef.current = null;
    if (playingId === file || file === "none") {
      setPlayingId(null);
      return;
    }
    const path = soundUrl(file);
    if (!path) return;
    const src = await getCachedSoundUrl(path);
    const audio = new Audio(src);
    audio.onended = () => setPlayingId(null);
    void audio.play();
    audioRef.current = audio;
    setPlayingId(file);
    setTimeout(() => {
      if (audioRef.current === audio) {
        audio.pause();
        audioRef.current = null;
        setPlayingId(null);
      }
    }, 3000);
  };

  const handleUpload = (type: "callerTune" | "ringtone") => {
    const input = document.createElement("input");
    input.type = "file";
    input.accept = "audio/*";
    input.onchange = async (e) => {
      const file = (e.target as HTMLInputElement).files?.[0];
      if (!file) return;
      if (file.size > 250 * 1024) {
        setUploadError("File too large (max 250KB).");
        return;
      }
      setUploadError(null);
      setUploadingTune(true);
      try {
        const { filename, id } = await goApi.uploadSound(type === "callerTune" ? "caller_tune" : "ringtone", file);
        const entry: SoundEntry = { id: filename, name: file.name.replace(/\.[^.]+$/, ""), soundId: id };
        if (type === "callerTune") {
          setCustomCallerTunes((p) => [...p, entry]);
          saveSettings({ callerTune: filename });
        } else {
          setCustomRingtones((p) => [...p, entry]);
          saveSettings({ ringtone: filename });
        }
        invalidateSoundCache();
      } catch {
        setUploadError("Upload failed. Please try again.");
      } finally {
        setUploadingTune(false);
      }
    };
    input.click();
  };

  const handleDeleteSound = async (type: "callerTune" | "ringtone") => {
    const current = type === "callerTune" ? settings.callerTune : settings.ringtone;
    const list = type === "callerTune" ? customCallerTunes : customRingtones;
    const entry = list.find((t) => t.id === current);
    if (!entry?.soundId) return;
    setUploadError(null);
    try {
      await goApi.deleteSound(entry.soundId);
      if (type === "callerTune") {
        setCustomCallerTunes((p) => p.filter((t) => t.id !== current));
        saveSettings({ callerTune: "caller_tune.wav" });
      } else {
        setCustomRingtones((p) => p.filter((t) => t.id !== current));
        saveSettings({ ringtone: "ringtone.wav" });
      }
      invalidateSoundCache();
    } catch {
      setUploadError("Delete failed. Please try again.");
    }
  };

  const handleForwardingChange = (type: "busy" | "noAnswer" | "unavailable", value: string) => {
    const target = value || undefined;
    setForwarding(type, target);
    saveForwarding(type, target);
  };

  return (
    <div className="w-full space-y-5 p-4 sm:p-6">
      <PageHeader
        title="Extension & Voice Settings"
        description="Customize your caller profile, ringtones, call forwarding, and PSTN bridge."
        actions={
          <SegmentedTabs
            value={activeTab}
            onChange={setActiveTab}
            options={[
              { value: "general", label: "General" },
              { value: "call", label: "Call Rules" },
              { value: "pstn", label: "PSTN & Caller ID" },
            ]}
          />
        }
      />

      {saveError && (
        <p role="alert" className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {saveError}
        </p>
      )}

      {activeTab === "general" && (
        <div className="space-y-4">
          <SectionCard title="Profile & Caller Identity">
            <div className="space-y-4">
              <div className="flex items-center gap-3">
                <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-primary/15 text-base font-bold text-primary">
                  {(settings.displayName || user?.name)?.slice(0, 2).toUpperCase() || user?.extension}
                </div>
                <div>
                  <p className="font-semibold">{settings.displayName || user?.name || user?.extension}</p>
                  <p className="font-mono text-xs text-muted-foreground">ext. {user?.extension}</p>
                  {user?.mobile && <p className="text-xs text-muted-foreground">{user.mobile}</p>}
                </div>
              </div>
              <Separator className="opacity-50" />
              <div className="grid gap-4 sm:grid-cols-2">
                <FormField label="Account name" hint="Shown in the workspace and directory.">
                  <div className="flex gap-2">
                    <Input
                      value={accountName}
                      placeholder={user?.extension || "Your name"}
                      onChange={(e) => { setAccountName(e.target.value); setNameSaved(false); }}
                      onKeyDown={(e) => e.key === "Enter" && void handleSaveName()}
                    />
                    <Button
                      size="sm"
                      onClick={() => void handleSaveName()}
                      disabled={savingName || !accountName.trim() || accountName.trim() === user?.name}
                    >
                      {savingName ? "Saving…" : nameSaved ? "Saved" : "Save"}
                    </Button>
                  </div>
                </FormField>
                <FormField label="Outbound caller display name" hint="Shown to peers you dial.">
                  <Input
                    value={settings.displayName || ""}
                    placeholder={user?.name || user?.extension || "Your name"}
                    onChange={(e) => setSettings({ displayName: e.target.value })}
                  />
                </FormField>
              </div>
            </div>
          </SectionCard>

          {allowUserDnd && (
            <Card className="border-border/60 bg-card/70">
              <CardContent className="flex items-center gap-3 p-4">
                <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground">
                  <BellOff className="h-4 w-4" />
                </span>
                <div className="flex-1">
                  <ToggleRow
                    label="Do Not Disturb"
                    hint="Silence incoming calls and route straight to voicemail."
                    checked={settings.dnd}
                    onChange={(v) => saveSettings({ dnd: v })}
                  />
                </div>
              </CardContent>
            </Card>
          )}

          <SectionCard title="Audio & Sounds" icon={Volume2}>
            <div className="space-y-3">
              <ToggleRow label="Enable UI & call sounds" checked={settings.soundsEnabled} onChange={(v) => saveSettings({ soundsEnabled: v })} />
              <Separator className="opacity-40" />
              <ToggleRow label="DTMF keypad tones" checked={settings.dtmfEnabled} onChange={(v) => saveSettings({ dtmfEnabled: v })} />
              <Separator className="opacity-40" />
              <div className="grid gap-4 sm:grid-cols-2">
                <SoundPickerRow
                  label="Caller Tune"
                  icon={Music}
                  value={settings.callerTune}
                  options={CALLER_TUNES}
                  customOptions={customCallerTunes}
                  playingId={playingId}
                  busy={uploadingTune}
                  onChange={(v) => saveSettings({ callerTune: v })}
                  onPlay={() => void playPreview(settings.callerTune)}
                  onUpload={() => handleUpload("callerTune")}
                  onDelete={() => void handleDeleteSound("callerTune")}
                />
                <SoundPickerRow
                  label="Ringtone"
                  icon={Radio}
                  value={settings.ringtone}
                  options={RINGTONES}
                  customOptions={customRingtones}
                  playingId={playingId}
                  busy={uploadingTune}
                  onChange={(v) => saveSettings({ ringtone: v })}
                  onPlay={() => void playPreview(settings.ringtone)}
                  onUpload={() => handleUpload("ringtone")}
                  onDelete={() => void handleDeleteSound("ringtone")}
                />
              </div>
              {uploadError && <p className="text-xs text-destructive">{uploadError}</p>}
            </div>
          </SectionCard>

          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <a
              href={REPO_URL}
              target="_blank"
              rel="noopener noreferrer"
              className="flex items-center gap-2 text-xs text-muted-foreground hover:text-foreground"
            >
              <GithubIcon className="h-4 w-4" />
              <span>Source on GitHub · v{APP_VERSION}</span>
            </a>
            <div className="flex items-center gap-2">
              <Button variant="outline" size="sm" className="text-destructive" onClick={() => setShowDeleteDialog(true)}>
                <Trash2 className="h-3.5 w-3.5" /> Delete Account
              </Button>
              <Button variant="destructive" size="sm" className="lg:hidden" onClick={logout}>
                <LogOut className="h-3.5 w-3.5" /> Sign Out
              </Button>
            </div>
          </div>
        </div>
      )}

      {activeTab === "call" && (
        <div className="space-y-4">
          <SectionCard title="Call Forwarding" icon={PhoneForwarded}>
            <div className="grid gap-3 sm:grid-cols-3">
              {([
                ["busy", "On Busy"],
                ["noAnswer", "On No Answer"],
                ["unavailable", "On Unavailable"],
              ] as const).map(([key, label]) => (
                <FormField key={key} label={label}>
                  <Input
                    placeholder="Extension"
                    className="font-mono"
                    value={settings.forwarding[key] || ""}
                    onChange={(e) => handleForwardingChange(key, e.target.value)}
                  />
                </FormField>
              ))}
            </div>
          </SectionCard>

          {user?.extension && <FollowMeCard extension={user.extension} />}

          <SectionCard title="Blocked Numbers" icon={Shield}>
            <div className="space-y-3">
              {settings.blockedNumbers.length === 0 ? (
                <p className="text-xs text-muted-foreground">No blocked numbers.</p>
              ) : (
                <div className="flex flex-wrap gap-1.5">
                  {settings.blockedNumbers.map((num) => (
                    <Badge
                      key={num}
                      variant="secondary"
                      className="cursor-pointer hover:bg-destructive/20"
                      onClick={() => { removeBlockedNumber(num); unblockNumber(num); }}
                    >
                      {num} ×
                    </Badge>
                  ))}
                </div>
              )}
              <form
                className="flex gap-2"
                onSubmit={(e) => {
                  e.preventDefault();
                  const input = e.currentTarget.querySelector("input") as HTMLInputElement;
                  const val = input.value.trim();
                  if (val) {
                    addBlockedNumber(val);
                    blockNumber(val);
                    input.value = "";
                  }
                }}
              >
                <Input placeholder="Add number to block…" className="flex-1" />
                <Button type="submit" size="sm" variant="secondary">Block</Button>
              </form>
            </div>
          </SectionCard>

          <SectionCard title="Recording & Voicemail" icon={Mic}>
            <div className="space-y-2">
              <ToggleRow
                label="Record all calls"
                hint="Saved recordings appear in the Control Plane."
                checked={settings.recordingEnabled}
                onChange={(v) => saveSettings({ recordingEnabled: v })}
              />
              <Separator className="opacity-40" />
              <ToggleRow
                label="Enable voicemail"
                hint="Allow unanswered calls to leave audio messages."
                checked={settings.voicemailEnabled}
                onChange={(v) => saveSettings({ voicemailEnabled: v })}
              />
            </div>
          </SectionCard>

          <SectionCard title="Notifications" icon={Bell}>
            <div className="space-y-2">
              <ToggleRow
                label="Missed-call push"
                checked={settings.notifyMissedPush}
                onChange={(v) => saveSettings({ notifyMissedPush: v })}
              />
              <ToggleRow
                label="Voicemail push"
                checked={settings.notifyVoicemailPush}
                onChange={(v) => saveSettings({ notifyVoicemailPush: v })}
              />
              <ToggleRow
                label="Missed-call email"
                checked={settings.notifyMissedEmail}
                onChange={(v) => saveSettings({ notifyMissedEmail: v })}
              />
              <ToggleRow
                label="Voicemail email"
                checked={settings.notifyVoicemailEmail}
                onChange={(v) => saveSettings({ notifyVoicemailEmail: v })}
              />
              <Separator className="opacity-40" />
              <FormField label="Notification email" hint="Where email notifications go. Leave empty for none.">
                <Input
                  type="email"
                  placeholder="you@example.com"
                  value={settings.notificationEmail}
                  onChange={(e) => saveSettings({ notificationEmail: e.target.value.trim() }, { typing: true })}
                />
              </FormField>
            </div>
          </SectionCard>
        </div>
      )}

      {activeTab === "pstn" && (
        <div className="space-y-4">
          <SectionCard title="Browser → Phone Fallback" icon={Globe}>
            <div className="space-y-3">
              <ToggleRow
                label="Enable PSTN fallback"
                hint="When your apps can't take a call, ring this number through the SIP trunk."
                checked={settings.pstnEnabled}
                onChange={(v) => saveSettings({ pstnEnabled: v })}
              />
              {settings.pstnEnabled && (
                <FormField label="Mobile for PSTN routing" hint="Leave empty to use your account mobile.">
                  <PhoneInput
                    value={settings.pstnMobile || ""}
                    countryCode={settings.pstnCountryCode || "+91"}
                    onValueChange={(v) => saveSettings({ pstnMobile: v }, { typing: true })}
                    onCountryCodeChange={(v) => saveSettings({ pstnCountryCode: v })}
                  />
                </FormField>
              )}
            </div>
          </SectionCard>

          <CallerIdPanel />
          <BalancePanel />

          <SectionCard title="Phone → Browser Forwarding" icon={Phone}>
            <div className="space-y-3">
              <ToggleRow
                label="Forward incoming PSTN calls"
                hint="Send calls from your phone number to your browser, another extension, or an IVR menu."
                checked={settings.pstnForwardToBrowser}
                onChange={(v) => { setSettings({ pstnForwardToBrowser: v }); savePstnForward(); }}
              />
              {settings.pstnForwardToBrowser && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <FormField label="Your DID / phone number" hint="With country code. Leave empty to use your account mobile.">
                    <Input
                      placeholder="+919876543210"
                      className="font-mono"
                      inputMode="tel"
                      value={settings.pstnForwardNumber || ""}
                      onChange={(e) => {
                        setSettings({ pstnForwardNumber: e.target.value });
                        savePstnForward({ typing: true });
                      }}
                    />
                  </FormField>
                  <FormField label="Forward target (extension or IVR)" hint="e.g. 5000 for demo IVR">
                    <Input
                      placeholder={user?.extension || "1001"}
                      className="font-mono"
                      value={settings.pstnForwardTarget || ""}
                      onChange={(e) => {
                        setSettings({ pstnForwardTarget: e.target.value });
                        savePstnForward({ typing: true });
                      }}
                    />
                  </FormField>
                </div>
              )}
            </div>
          </SectionCard>
        </div>
      )}

      <ConfirmDialog
        open={showDeleteDialog}
        title="Delete account?"
        description={`This will permanently close extension ${user?.extension}.`}
        confirmLabel="Delete"
        onCancel={() => setShowDeleteDialog(false)}
        onConfirm={() => {
          logout();
          setShowDeleteDialog(false);
        }}
      />
    </div>
  );
}
