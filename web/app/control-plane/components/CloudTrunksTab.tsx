"use client";

import { useEffect, useState } from "react";
import { Cloud, MessageSquare, PhoneOutgoing, RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { FormField, InfoBanner, PageHeader, SectionCard, StatusBadge } from "../../components/ui/saas-kit";
import { goApi, type CloudTrunk, type CloudTrunkResult } from "../../lib/go-api";

const PROVIDERS: Record<string, { label: string; env: string; script: string; scriptHint: string }> = {
  twilio: {
    label: "Twilio",
    env: "TWILIO_ENABLED",
    script: "<Response><Say>This is a test call from Enjoys Voice.</Say></Response>",
    scriptHint: "TwiML, or leave empty and give an answer URL.",
  },
  telnyx: {
    label: "Telnyx",
    env: "TELNYX_ENABLED",
    script: "",
    scriptHint: "Not needed: Telnyx calls run through your connection.",
  },
  plivo: {
    label: "Plivo",
    env: "PLIVO_ENABLED",
    script: "",
    scriptHint: "Plivo needs an answer URL that returns Plivo XML.",
  },
  vonage: {
    label: "Vonage",
    env: "VONAGE_ENABLED",
    script: '[{"action":"talk","text":"This is a test call from Enjoys Voice."}]',
    scriptHint: "An NCCO JSON array, or leave empty and give an answer URL.",
  },
};

type Action = "call" | "sms";
type Outcome = { ok: true; result: CloudTrunkResult } | { ok: false; message: string };

export function CloudTrunksTab() {
  const [trunks, setTrunks] = useState<CloudTrunk[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = () => {
    setError(null);
    goApi.cloudTrunks
      .list()
      .then(setTrunks)
      .catch((e: Error) => setError(e.message || "Couldn't load cloud trunks"));
  };

  useEffect(load, []);

  const enabled = trunks?.filter((t) => t.enabled).length ?? 0;

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Cloud}
        title="Cloud Trunks"
        description="PSTN providers the engine can place calls and send texts through."
        badge={trunks ? <StatusBadge label={`${enabled} of ${trunks.length} on`} tone={enabled ? "success" : "neutral"} /> : undefined}
        actions={
          <Button variant="outline" size="sm" onClick={load}>
            <RefreshCw className="h-3.5 w-3.5" /> Refresh
          </Button>
        }
      />

      <InfoBanner>
        Providers are turned on with server environment variables (for example <span className="font-mono">TWILIO_ENABLED=true</span>{" "}
        plus the account keys), then the API is restarted. Keys never reach the browser.
      </InfoBanner>

      {error && <InfoBanner tone="danger">{error}</InfoBanner>}

      {!trunks && !error ? (
        <div className="grid gap-4 lg:grid-cols-2">
          {Array.from({ length: 4 }).map((_, i) => (
            <Skeleton key={i} className="h-40 w-full rounded-xl" />
          ))}
        </div>
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          {trunks?.map((t) => <TrunkCard key={t.name} trunk={t} />)}
        </div>
      )}
    </div>
  );
}

function TrunkCard({ trunk }: { trunk: CloudTrunk }) {
  const meta = PROVIDERS[trunk.name] ?? { label: trunk.name, env: `${trunk.name.toUpperCase()}_ENABLED`, script: "", scriptHint: "" };
  const [action, setAction] = useState<Action | null>(null);

  return (
    <SectionCard
      title={meta.label}
      icon={Cloud}
      actions={<StatusBadge label={trunk.enabled ? "On" : "Not configured"} tone={trunk.enabled ? "success" : "neutral"} dot />}
    >
      {trunk.enabled && trunk.sip ? (
        <div className="space-y-4">
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-sm">
            <dt className="text-xs text-muted-foreground">SIP</dt>
            <dd className="truncate font-mono text-xs">
              {trunk.sip.host || "—"}
              {trunk.sip.port ? `:${trunk.sip.port}` : ""}
              {trunk.sip.transport ? ` · ${trunk.sip.transport}` : ""}
            </dd>
            <dt className="text-xs text-muted-foreground">Caller ID</dt>
            <dd className="font-mono text-xs">{trunk.sip.callerId || "—"}</dd>
          </dl>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant={action === "call" ? "secondary" : "outline"} onClick={() => setAction(action === "call" ? null : "call")}>
              <PhoneOutgoing className="h-3.5 w-3.5" /> Test call
            </Button>
            <Button size="sm" variant={action === "sms" ? "secondary" : "outline"} onClick={() => setAction(action === "sms" ? null : "sms")}>
              <MessageSquare className="h-3.5 w-3.5" /> Send SMS
            </Button>
          </div>
          {action === "call" && <TestCallForm provider={trunk.name} callerId={trunk.sip.callerId} script={meta.script} scriptHint={meta.scriptHint} />}
          {action === "sms" && <SmsForm provider={trunk.name} callerId={trunk.sip.callerId} />}
        </div>
      ) : (
        <p className="text-xs text-muted-foreground">
          Off. Set <span className="font-mono">{meta.env}=true</span> and the {meta.label} keys on the server to use it.
        </p>
      )}
    </SectionCard>
  );
}

function TestCallForm({ provider, callerId, script, scriptHint }: { provider: string; callerId?: string; script: string; scriptHint: string }) {
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [answerUrl, setAnswerUrl] = useState("");
  const [instructions, setInstructions] = useState(script);
  const [busy, setBusy] = useState(false);
  const [outcome, setOutcome] = useState<Outcome | null>(null);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!to.trim() || busy) return;
    setBusy(true);
    setOutcome(null);
    try {
      const result = await goApi.cloudTrunks.testCall(provider, {
        to: to.trim(),
        from: from.trim() || undefined,
        answerUrl: answerUrl.trim() || undefined,
        instructions: answerUrl.trim() ? undefined : instructions.trim() || undefined,
      });
      setOutcome({ ok: true, result });
    } catch (err) {
      setOutcome({ ok: false, message: (err as Error).message || "The call couldn't be placed" });
    } finally {
      setBusy(false);
    }
  };

  return (
    <form onSubmit={submit} className="space-y-3 rounded-lg border border-border/60 p-3">
      <div className="grid gap-3 sm:grid-cols-2">
        <FormField label="Call this number">
          <Input value={to} onChange={(e) => setTo(e.target.value)} placeholder="+919876543210" className="font-mono" inputMode="tel" required />
        </FormField>
        <FormField label="From" hint={callerId ? `Defaults to ${callerId}` : "Required: no default caller ID"}>
          <Input value={from} onChange={(e) => setFrom(e.target.value)} placeholder={callerId || "+14155550100"} className="font-mono" inputMode="tel" />
        </FormField>
      </div>
      <FormField label="Answer URL" hint="Optional. Used instead of the script below.">
        <Input value={answerUrl} onChange={(e) => setAnswerUrl(e.target.value)} placeholder="https://example.com/answer" className="font-mono" />
      </FormField>
      {!answerUrl.trim() && (
        <FormField label="Script" hint={scriptHint}>
          <Textarea value={instructions} onChange={(e) => setInstructions(e.target.value)} rows={3} className="font-mono text-xs" />
        </FormField>
      )}
      <ResultLine outcome={outcome} okText="Call placed" />
      <Button type="submit" size="sm" disabled={busy || !to.trim()}>
        {busy ? "Calling…" : "Place test call"}
      </Button>
    </form>
  );
}

function SmsForm({ provider, callerId }: { provider: string; callerId?: string }) {
  const [to, setTo] = useState("");
  const [from, setFrom] = useState("");
  const [text, setText] = useState("Test message from Enjoys Voice.");
  const [busy, setBusy] = useState(false);
  const [outcome, setOutcome] = useState<Outcome | null>(null);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!to.trim() || !text.trim() || busy) return;
    setBusy(true);
    setOutcome(null);
    try {
      const result = await goApi.cloudTrunks.sendSms(provider, { to: to.trim(), from: from.trim() || undefined, text: text.trim() });
      setOutcome({ ok: true, result });
    } catch (err) {
      setOutcome({ ok: false, message: (err as Error).message || "The message couldn't be sent" });
    } finally {
      setBusy(false);
    }
  };

  return (
    <form onSubmit={submit} className="space-y-3 rounded-lg border border-border/60 p-3">
      <div className="grid gap-3 sm:grid-cols-2">
        <FormField label="Send to">
          <Input value={to} onChange={(e) => setTo(e.target.value)} placeholder="+919876543210" className="font-mono" inputMode="tel" required />
        </FormField>
        <FormField label="From" hint={callerId ? `Defaults to ${callerId}` : "Required: no default sender"}>
          <Input value={from} onChange={(e) => setFrom(e.target.value)} placeholder={callerId || "+14155550100"} className="font-mono" inputMode="tel" />
        </FormField>
      </div>
      <FormField label="Message">
        <Textarea value={text} onChange={(e) => setText(e.target.value)} rows={2} maxLength={480} />
      </FormField>
      <ResultLine outcome={outcome} okText="Message sent" />
      <Button type="submit" size="sm" disabled={busy || !to.trim() || !text.trim()}>
        {busy ? "Sending…" : "Send SMS"}
      </Button>
    </form>
  );
}

function ResultLine({ outcome, okText }: { outcome: Outcome | null; okText: string }) {
  if (!outcome) return null;
  if (!outcome.ok) return <InfoBanner tone="danger">{outcome.message}</InfoBanner>;
  return (
    <InfoBanner tone="success">
      {okText}
      {outcome.result.status ? ` (${outcome.result.status})` : ""}
      {outcome.result.id ? <span className="font-mono"> · {outcome.result.id}</span> : null}
    </InfoBanner>
  );
}
