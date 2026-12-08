"use client";

import { useEffect, useState } from "react";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { FormField } from "../../../components/ui/saas-kit";
import { goApi, type GoTtsProvider } from "../../../lib/go-api";
import { VoicePicker } from "../../components/VoicePicker";

const INHERIT = "inherit";

const PROVIDER_NAMES: Record<string, string> = {
  kokoro: "Kokoro (self-hosted)",
  cartesia: "Cartesia",
  deepgram: "Deepgram",
  sarvam: "Sarvam",
  speechmatics: "Speechmatics",
};

let providersCache: GoTtsProvider[] | null = null;

function useTtsProviders(): GoTtsProvider[] {
  const [providers, setProviders] = useState<GoTtsProvider[]>(providersCache ?? []);
  useEffect(() => {
    if (providersCache) return;
    let active = true;
    goApi.tts
      .providers()
      .then((list) => {
        providersCache = list ?? [];
        if (active) setProviders(providersCache);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);
  return providers;
}

/**
 * Picks the TTS engine for spoken prompts. Leaving it on `inheritLabel`
 * keeps the next level's choice (prompt → flow → workspace default).
 */
export function VoiceChoice({
  provider,
  voice,
  inheritLabel,
  sampleText,
  disabled,
  onChange,
}: {
  provider: string;
  voice: string;
  inheritLabel: string;
  sampleText: string;
  disabled?: boolean;
  onChange: (provider: string, voice: string) => void;
}) {
  const providers = useTtsProviders();
  const items: Record<string, string> = { [INHERIT]: inheritLabel };
  for (const p of providers) {
    items[p.id] = `${PROVIDER_NAMES[p.id] ?? p.id}${p.configured ? "" : " (not configured)"}`;
  }
  if (provider && !(provider in items)) items[provider] = PROVIDER_NAMES[provider] ?? provider;

  return (
    <div className="space-y-2">
      <FormField label="Text-to-speech engine">
        <Select
          items={items}
          value={provider || INHERIT}
          disabled={disabled}
          onValueChange={(v) => {
            const next = !v || v === INHERIT ? "" : String(v);
            if (next !== provider) onChange(next, "");
          }}
        >
          <SelectTrigger className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {Object.entries(items).map(([id, label]) => (
              <SelectItem key={id} value={id}>
                {label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </FormField>
      {provider && !disabled && (
        <VoicePicker
          provider={provider}
          value={voice}
          language="en"
          sampleText={sampleText}
          onChange={(v) => onChange(provider, v)}
        />
      )}
    </div>
  );
}
