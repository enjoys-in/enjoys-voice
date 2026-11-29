"use client";

import { useState, type ReactNode } from "react";
import Link from "next/link";
import { Menu, Phone, type LucideIcon } from "lucide-react";
import { Sheet, SheetContent, SheetTitle } from "@/components/ui/sheet";
import { Button } from "@/components/ui/button";
import { BrandMark } from "../BrandMark";
import { ThemeToggle } from "../ui/ThemeToggle";
import { useBranding } from "../../hooks/useBranding";
import { cn } from "@/lib/utils";

export interface NavItem {
  id: string;
  label: string;
  icon: LucideIcon;
  badge?: number | string;
  href?: string;
}

export interface NavGroup {
  title?: string;
  items: NavItem[];
}

interface WorkspaceShellProps {
  groups: NavGroup[];
  activeId: string;
  onSelect: (id: string) => void;
  title?: string;
  headerLeft?: ReactNode;
  headerRight?: ReactNode;
  footer?: ReactNode;
  brandSubtitle?: string;
  /** Hide outer padding/scroll wrapper when rendering a full-bleed canvas like IVR Builder. */
  fullBleed?: boolean;
  bottomNav?: ReactNode;
  children: ReactNode;
}

function SidebarContent({
  groups,
  activeId,
  onSelect,
  brandName,
  logoUrl,
  brandSubtitle,
  footer,
}: {
  groups: NavGroup[];
  activeId: string;
  onSelect: (id: string) => void;
  brandName: string;
  logoUrl?: string;
  brandSubtitle?: string;
  footer?: ReactNode;
}) {
  return (
    <div className="flex h-full flex-col bg-sidebar text-sidebar-foreground">
      <div className="flex h-16 shrink-0 items-center gap-2.5 px-4">
        {logoUrl ? (
          // eslint-disable-next-line @next/next/no-img-element
          <img src={logoUrl} alt={brandName} className="h-8 w-8 rounded-lg object-contain" />
        ) : (
          <BrandMark className="h-8 w-8 shrink-0 rounded-lg shadow-md shadow-primary/30" />
        )}
        <div className="min-w-0">
          <p className="truncate text-[15px] font-semibold leading-none tracking-tight">{brandName}</p>
          <p className="mt-1 truncate text-[11px] text-muted-foreground">
            {brandSubtitle || "Cloud VoIP & IVR"}
          </p>
        </div>
      </div>

      <nav className="flex-1 space-y-5 overflow-y-auto px-3 py-2">
        {groups.map((group, idx) => (
          <div key={group.title ?? idx} className="space-y-1">
            {group.title && (
              <p className="px-2.5 pb-1 text-[11px] font-medium uppercase tracking-wide text-muted-foreground/80">
                {group.title}
              </p>
            )}
            {group.items.map(({ id, label, icon: Icon, badge, href }) => {
              const active = id === activeId;
              const cls = cn(
                "group flex w-full items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13px] transition-colors",
                active
                  ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                  : "text-muted-foreground hover:bg-sidebar-accent/60 hover:text-sidebar-foreground",
              );
              const content = (
                <>
                  <Icon
                    className={cn(
                      "h-4 w-4 shrink-0 transition-colors",
                      active ? "text-primary" : "text-muted-foreground group-hover:text-foreground",
                    )}
                  />
                  <span className="flex-1 truncate text-left">{label}</span>
                  {badge !== undefined && badge !== 0 && (
                    <span className="inline-flex min-w-5 items-center justify-center rounded-full bg-primary/15 px-1.5 py-0.5 text-[10px] font-semibold text-primary tabular-nums">
                      {badge}
                    </span>
                  )}
                </>
              );
              if (href) {
                return (
                  <Link key={id} href={href} onClick={() => onSelect(id)} className={cls}>
                    {content}
                  </Link>
                );
              }
              return (
                <button key={id} type="button" onClick={() => onSelect(id)} className={cls}>
                  {content}
                </button>
              );
            })}
          </div>
        ))}
      </nav>

      {footer && <div className="border-t border-sidebar-border p-3">{footer}</div>}
    </div>
  );
}

export function WorkspaceShell({
  groups,
  activeId,
  onSelect,
  title,
  headerLeft,
  headerRight,
  footer,
  brandSubtitle,
  fullBleed = false,
  bottomNav,
  children,
}: WorkspaceShellProps) {
  const { brandName, logoUrl } = useBranding();
  const [mobileOpen, setMobileOpen] = useState(false);

  const handleSelect = (id: string) => {
    onSelect(id);
    setMobileOpen(false);
  };

  return (
    <div className="flex h-dvh bg-background text-foreground">
      {/* Desktop rail */}
      <aside className="hidden w-64 shrink-0 border-r border-sidebar-border lg:block">
        <SidebarContent
          groups={groups}
          activeId={activeId}
          onSelect={handleSelect}
          brandName={brandName}
          logoUrl={logoUrl}
          brandSubtitle={brandSubtitle}
          footer={footer}
        />
      </aside>

      {/* Mobile slide-over navigation */}
      <Sheet open={mobileOpen} onOpenChange={setMobileOpen}>
        <SheetContent side="left" className="w-72 p-0">
          <SheetTitle className="sr-only">Navigation</SheetTitle>
          <SidebarContent
            groups={groups}
            activeId={activeId}
            onSelect={handleSelect}
            brandName={brandName}
            logoUrl={logoUrl}
            brandSubtitle={brandSubtitle}
            footer={footer}
          />
        </SheetContent>
      </Sheet>

      <div className="flex min-w-0 flex-1 flex-col">
        {!fullBleed && (
          <header className="flex h-16 shrink-0 items-center justify-between gap-3 border-b border-border bg-background/80 px-4 backdrop-blur-lg lg:px-6">
            <div className="flex min-w-0 items-center gap-2.5">
              <Button
                variant="ghost"
                size="icon-sm"
                className="lg:hidden"
                onClick={() => setMobileOpen(true)}
                aria-label="Open menu"
              >
                <Menu className="h-4 w-4" />
              </Button>
              {headerLeft ?? (
                <div className="flex items-center gap-2">
                  <Phone className="h-4 w-4 text-primary lg:hidden" />
                  <h2 className="truncate text-sm font-semibold sm:text-base">{title}</h2>
                </div>
              )}
            </div>
            <div className="flex items-center gap-2">
              {headerRight}
              <ThemeToggle />
            </div>
          </header>
        )}

        <main
          className={cn(
            "min-h-0 flex-1",
            fullBleed ? "flex flex-col overflow-hidden" : "overflow-y-auto pb-16 lg:pb-0",
          )}
        >
          {children}
        </main>

        {bottomNav && !fullBleed && <div className="lg:hidden">{bottomNav}</div>}
      </div>
    </div>
  );
}
