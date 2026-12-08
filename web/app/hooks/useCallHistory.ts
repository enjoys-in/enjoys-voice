"use client";

import { useState, useEffect, useCallback } from "react";
import { goApi } from "../lib/go-api";
import type { CallRecord } from "../types";
import { useAuthStore, useCallStore } from "../stores";

const STALE_MS = 30_000; // Only refetch if older than 30s
// The engine writes the call's final status shortly after it ends.
const AFTER_CALL_MS = 2_000;
let lastFetchedAt = 0;
let cachedCalls: CallRecord[] = [];

export function resetCallHistoryCache() {
  lastFetchedAt = 0;
  cachedCalls = [];
}

// Any call that ends (answered, declined or missed) makes the history stale.
useCallStore.subscribe((s, prev) => {
  if (prev.activeCall && !s.activeCall) lastFetchedAt = 0;
});

export function useCallHistory() {
  const [calls, setCalls] = useState<CallRecord[]>(cachedCalls);
  const [loading, setLoading] = useState(!cachedCalls.length);
  const [error, setError] = useState<string | null>(null);
  const { user } = useAuthStore();

  const fetch = useCallback(async (force = false) => {
    if (!user) return;
    if (!force && Date.now() - lastFetchedAt < STALE_MS) {
      // Use cached data if still fresh
      if (cachedCalls.length)
        setCalls((prev) => (prev === cachedCalls ? prev : cachedCalls));
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const data = await goApi.getCallsByUser(user.extension);
      cachedCalls = data;
      lastFetchedAt = Date.now();
      setCalls(data);
    } catch {
      try {
        const data = await goApi.getCalls();
        cachedCalls = data;
        lastFetchedAt = Date.now();
        setCalls(data);
      } catch {
        setError("Failed to load call history");
      }
    } finally {
      setLoading(false);
    }
  }, [user]);

  useEffect(() => {
    fetch();
  }, [fetch]);

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const unsubscribe = useCallStore.subscribe((s, prev) => {
      if (prev.activeCall && !s.activeCall) {
        clearTimeout(timer);
        timer = setTimeout(() => void fetch(true), AFTER_CALL_MS);
      }
    });
    return () => {
      unsubscribe();
      clearTimeout(timer);
    };
  }, [fetch]);

  const refresh = useCallback(() => fetch(true), [fetch]);

  const clearHistory = useCallback(async () => {
    if (!user) return;
    // Purge on the server first so the logs don't reappear on the next fetch;
    // then clear the local cache + state. Local clear still runs on failure.
    try {
      await goApi.clearCallsByUser(user.extension);
    } catch {
      setError("Failed to clear call history");
    }
    cachedCalls = [];
    lastFetchedAt = Date.now();
    setCalls([]);
  }, [user]);

  return { calls, loading, error, refresh, clearHistory };
}
