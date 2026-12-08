"use client";

import { useEffect, useState } from "react";
import { Loader2, Play } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { FormField } from "../../components/ui/saas-kit";
import { goApi, GoApiError, type GoTtsVoice } from "../../lib/go-api";

const SAMPLE_TEXT = "Hi, thanks for calling. How can I help you today?";

function voiceLabel(v: GoTtsVoice): string {
  return [v.name, v.language, v.gender].filter(Boolean).join(" · ");
}

function previewError(err: unknown): string {
  if (err instanceof GoApiError) {
    if (err.status === 429) return "Too many previews. Wait a moment and try again.";
    if (err.status === 503) return "This provider isn't configured on the server.";
    return err.message;
  }
  return "Couldn't play this voice.";
}

export function VoicePicker({
  provider,
  value,
  language,
  sampleText,
  onChange,
}: {
  provider: string;
  value: string;
  language: string;
  sampleText: string;
  onChange: (voice: string) => void;
}) {
  const [voices, setVoices] = useState<GoTtsVoice[] | null>(null);
  const [configured, setConfigured] = useState(true);
  const [playing, setPlaying] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    setVoices(null);
    setConfigured(true);
    setError(null);
    goApi.tts
      .voices(provider)
      .catch(() => [])
      .then((list) => {
        if (active) setVoices(list ?? []);
      });
    goApi.tts
      .providers()
      .then((list) => {
        if (active) setConfigured(list?.find((p) => p.id === provider)?.configured ?? true);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [provider]);

  const testVoice = async () => {
    setPlaying(true);
    setError(null);
    let url = "";
    try {
      const blob = await goApi.tts.preview({ text: sampleText.trim() || SAMPLE_TEXT, provider, voice: value, language });
      url = URL.createObjectURL(blob);
      const audio = new Audio(url);
      await new Promise<void>((resolve, reject) => {
        audio.onended = () => resolve();
        audio.onerror = () => reject(new Error("playback failed"));
        audio.play().catch(reject);
      });
    } catch (err) {
      setError(previewError(err));
    } finally {
      if (url) URL.revokeObjectURL(url);
      setPlaying(false);
    }
  };

  const items: Record<string, string> = Object.fromEntries((voices ?? []).map((v) => [v.id, voiceLabel(v)]));
  if (value && !(value in items)) items[value] = value;

  return (
    <FormField
      label="Voice"
      hint={configured ? undefined : `${provider} isn't configured on the server, so this agent can't speak with it yet.`}
      error={error ?? undefined}
      action={
        <Button variant="ghost" size="xs" onClick={() => void testVoice()} disabled={playing || !configured}>
          {playing ? <Loader2 className="animate-spin" /> : <Play />} Test voice
        </Button>
      }
    >
      {voices === null ? (
        <Skeleton className="h-8 w-full rounded-lg" />
      ) : voices.length > 0 ? (
        <Select items={items} value={value || null} onValueChange={(v) => onChange(v ?? "")}>
          <SelectTrigger className="w-full">
            <SelectValue placeholder="Provider default" />
          </SelectTrigger>
          <SelectContent>
            {Object.entries(items).map(([id, label]) => (
              <SelectItem key={id} value={id}>{label}</SelectItem>
            ))}
          </SelectContent>
        </Select>
      ) : (
        <Input value={value} maxLength={120} placeholder="Voice ID (empty = provider default)" onChange={(e) => onChange(e.target.value)} />
      )}
    </FormField>
  );
}
