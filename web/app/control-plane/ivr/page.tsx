"use client";

import { useState } from "react";
import Link from "next/link";
import { ArrowLeft, Shield } from "lucide-react";
import { buttonVariants } from "@/components/ui/button";
import { IvrStudio } from "./components/IvrStudio";

export default function IvrPage() {
  const [editing, setEditing] = useState(false);

  return (
    <div className="flex h-dvh flex-col bg-background">
      {!editing && (
        <header className="flex h-13 shrink-0 items-center justify-between border-b border-border/60 bg-background/85 px-4 backdrop-blur-md sm:px-6">
          <div className="flex items-center gap-3">
            <Link href="/control-plane" className={buttonVariants({ variant: "ghost", size: "sm" })}>
              <ArrowLeft className="h-4 w-4" />
              Control Plane
            </Link>
          </div>
          <Link href="/" className={buttonVariants({ variant: "outline", size: "sm" })}>
            <Shield className="h-3.5 w-3.5" />
            Workspace
          </Link>
        </header>
      )}
      <div className={editing ? "flex min-h-0 flex-1 flex-col overflow-hidden" : "min-h-0 flex-1 overflow-y-auto"}>
        <IvrStudio onEditingChange={setEditing} />
      </div>
    </div>
  );
}
