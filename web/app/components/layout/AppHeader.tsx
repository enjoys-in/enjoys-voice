"use client";

import Link from "next/link";
import { Shield, PhoneCall } from "lucide-react";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { Button, buttonVariants } from "@/components/ui/button";
import { StatusBadge } from "../ui/saas-kit";
import { useAuthStore } from "../../stores";

export function AppHeader({ onQuickDial }: { onQuickDial?: () => void }) {
  const { user } = useAuthStore();
  if (!user) return null;

  return (
    <div className="flex items-center gap-2 sm:gap-3">
      {onQuickDial && (
        <Button size="sm" variant="outline" onClick={onQuickDial} className="hidden sm:inline-flex">
          <PhoneCall className="h-3.5 w-3.5 text-success" />
          Dialer
        </Button>
      )}
      <Link
        href="/control-plane"
        className={buttonVariants({ variant: "outline", size: "sm" })}
        title={user.isAdmin ? "Open Control Plane" : "Open your Control Plane"}
      >
        <Shield className="h-3.5 w-3.5 text-primary" />
        <span className="hidden sm:inline">Control Plane</span>
      </Link>
      <StatusBadge label="SIP Ready" tone="success" dot className="hidden md:inline-flex" />
      <div className="flex items-center gap-2 rounded-full border border-border/60 bg-card/80 py-1 pr-2.5 pl-1">
        <Avatar className="h-6 w-6">
          <AvatarFallback className="bg-primary/15 text-[10px] font-semibold text-primary">
            {user.name?.slice(0, 2).toUpperCase() || user.extension.slice(0, 2)}
          </AvatarFallback>
        </Avatar>
        <div className="hidden leading-none sm:block">
          <p className="text-xs font-medium">{user.name || user.extension}</p>
          <p className="font-mono text-[10px] text-muted-foreground">ext. {user.extension}</p>
        </div>
      </div>
    </div>
  );
}
