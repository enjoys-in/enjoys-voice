"use client";

import { useState } from "react";
import { FileText, Phone } from "lucide-react";
import { Button } from "@/components/ui/button";
import { PageHeader, SectionCard, StatusBadge, TableSkeleton } from "../../components/ui/saas-kit";
import { CallRecordStatus, type CallRecord } from "../../types";
import { TranscriptDialog } from "./TranscriptDialog";

export function CallsTab({ calls, loading }: { calls: CallRecord[]; loading: boolean }) {
  const [transcriptFor, setTranscriptFor] = useState<string | null>(null);

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Phone}
        title={`Call Logs (${calls.length})`}
        description="Complete CDR ledger across inbound, outbound, and billed trunks."
      />

      <SectionCard title="Call Detail Records" flush>
        <div className="grid grid-cols-[1fr_1fr_1fr_auto_auto_auto_auto] gap-4 border-b border-border/50 px-4 py-2.5 text-xs font-medium text-muted-foreground">
          <span>From</span>
          <span>To</span>
          <span>Timestamp</span>
          <span>Direction</span>
          <span>Status</span>
          <span className="text-right">Cost</span>
          <span className="sr-only">Transcript</span>
        </div>
        {loading ? (
          <TableSkeleton cols={7} />
        ) : calls.length === 0 ? (
          <p className="px-4 py-10 text-center text-sm text-muted-foreground">No calls logged</p>
        ) : (
          calls.map((c) => {
            const bad =
              c.status === CallRecordStatus.Missed ||
              c.status === CallRecordStatus.Declined ||
              c.status === CallRecordStatus.Unreachable;
            const tone =
              c.status === CallRecordStatus.Answered ? "success" : bad ? "danger" : "neutral";
            return (
              <div
                key={c.id}
                className="grid grid-cols-[1fr_1fr_1fr_auto_auto_auto_auto] items-center gap-4 border-b border-border/30 px-4 py-3 text-sm last:border-0"
              >
                <span className="truncate font-medium">{c.fromName || c.from}</span>
                <span className="truncate font-mono text-xs">{c.to}</span>
                <span className="truncate text-xs text-muted-foreground">
                  {new Date(c.startTime).toLocaleString()}
                </span>
                <StatusBadge label={c.direction} tone="info" />
                <StatusBadge label={c.status} tone={tone} />
                <span className="text-right text-xs tabular-nums text-muted-foreground">
                  {c.cost && c.cost > 0 ? `${c.cost.toFixed(4)} ${c.currency || ""}`.trim() : "—"}
                </span>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  title="Transcript"
                  onClick={() => setTranscriptFor(c.id)}
                >
                  <FileText className="h-4 w-4" />
                </Button>
              </div>
            );
          })
        )}
      </SectionCard>

      <TranscriptDialog callId={transcriptFor} onClose={() => setTranscriptFor(null)} />
    </div>
  );
}
