"use client";

import { Workflow, Clock, Hash, Voicemail, Settings, type LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";

export type TabId =
  | "ivr"
  | "routing"
  | "aiagents"
  | "calls"
  | "contacts"
  | "keypad"
  | "voicemail"
  | "settings";

interface BottomNavProps {
  activeTab: TabId;
  onTabChange: (tab: TabId) => void;
  voicemailUnread?: number;
}

const tabs: { id: TabId; label: string; icon: LucideIcon }[] = [
  { id: "ivr", label: "IVR", icon: Workflow },
  { id: "calls", label: "Calls", icon: Clock },
  { id: "keypad", label: "Keypad", icon: Hash },
  { id: "voicemail", label: "Voicemail", icon: Voicemail },
  { id: "settings", label: "Settings", icon: Settings },
];

export function BottomNav({ activeTab, onTabChange, voicemailUnread = 0 }: BottomNavProps) {
  return (
    <nav className="fixed inset-x-0 bottom-0 z-40 border-t border-border/60 bg-background/90 backdrop-blur-xl safe-bottom">
      <div className="mx-auto flex h-16 max-w-md items-center justify-around">
        {tabs.map(({ id, label, icon: Icon }) => (
          <button
            key={id}
            onClick={() => onTabChange(id)}
            className={cn(
              "relative flex flex-col items-center gap-0.5 rounded-lg px-3 py-1.5 transition-colors",
              activeTab === id
                ? "text-primary"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            <Icon className="h-5 w-5" />
            {id === "voicemail" && voicemailUnread > 0 && (
              <span className="absolute top-1 right-1.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-destructive px-1 text-[9px] font-semibold leading-none text-white">
                {voicemailUnread > 9 ? "9+" : voicemailUnread}
              </span>
            )}
            <span className="text-[10px] font-medium">{label}</span>
          </button>
        ))}
      </div>
    </nav>
  );
}
