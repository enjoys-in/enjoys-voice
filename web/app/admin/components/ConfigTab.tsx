"use client";

import { useEffect, useState } from "react";
import { Settings } from "lucide-react";
import { Skeleton } from "@/components/ui/skeleton";
import { PageHeader, SectionCard } from "../../components/ui/saas-kit";
import { goApi } from "../../lib/go-api";

let cachedConfig: Record<string, string | number | boolean> | null = null;

export function ConfigTab() {
  const [config, setConfig] = useState<Record<string, string | number | boolean> | null>(cachedConfig);

  useEffect(() => {
    if (cachedConfig) return;
    goApi
      .getSystemConfig()
      .then((c) => {
        cachedConfig = c as unknown as Record<string, string | number | boolean>;
        setConfig(cachedConfig);
      })
      .catch(() => {});
  }, []);

  return (
    <div className="space-y-5">
      <PageHeader
        icon={Settings}
        title="Engine Configuration"
        description="Active SIP and media environment configuration reported by the server."
      />

      <SectionCard title="Runtime Parameters">
        {config ? (
          <div className="space-y-2 text-sm">
            {Object.entries(config).map(([key, val]) => (
              <div key={key} className="flex items-center justify-between gap-4 border-b border-border/30 pb-2 last:border-0 last:pb-0">
                <span className="font-mono text-xs text-muted-foreground">{key}</span>
                <span className="font-medium">{String(val)}</span>
              </div>
            ))}
          </div>
        ) : (
          <div className="space-y-2.5">
            {Array.from({ length: 6 }).map((_, i) => (
              <div key={i} className="flex justify-between">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-4 w-24" />
              </div>
            ))}
          </div>
        )}
      </SectionCard>
    </div>
  );
}
