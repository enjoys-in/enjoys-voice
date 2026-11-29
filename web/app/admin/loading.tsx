import { Skeleton } from "@/components/ui/skeleton";

export default function AdminLoading() {
  return (
    <div className="flex h-dvh bg-background">
      <aside className="hidden w-60 shrink-0 border-r border-border/60 bg-sidebar p-3 lg:flex lg:flex-col">
        <Skeleton className="mb-4 h-9 w-full rounded-lg" />
        <div className="flex-1 space-y-2">
          {Array.from({ length: 8 }).map((_, i) => (
            <Skeleton key={i} className="h-8 w-full rounded-lg" />
          ))}
        </div>
      </aside>
      <main className="flex-1 overflow-hidden p-6">
        <div className="mx-auto max-w-6xl space-y-6">
          <Skeleton className="h-9 w-52" />
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            {Array.from({ length: 4 }).map((_, i) => (
              <Skeleton key={i} className="h-24 rounded-xl" />
            ))}
          </div>
          <div className="grid gap-4 lg:grid-cols-2">
            <Skeleton className="h-64 rounded-xl" />
            <Skeleton className="h-64 rounded-xl" />
          </div>
        </div>
      </main>
    </div>
  );
}
