import { getGoApiBase } from "./runtime-config";

// v2 drops entries cached empty by v1 (they played as nothing: blob range errors).
const CACHE_NAME = "sounds-v2";
const STALE_CACHES = ["sounds-v1"];

/** A cached or fetched sound is only usable if it has audio bytes in it. */
async function audioBlob(response: Response): Promise<Blob | null> {
  if (!response.ok) return null;
  const blob = await response.blob();
  const type = blob.type || response.headers.get("content-type") || "";
  return blob.size > 0 && !type.startsWith("text/") ? blob : null;
}

/**
 * Get a sound URL from Cache Storage, falling back to network.
 * Caches the response for future use; an empty or broken cached copy is
 * dropped and fetched again, and anything unusable falls back to the path.
 */
export async function getCachedSoundUrl(path: string): Promise<string> {
  if (typeof window === "undefined" || !("caches" in window)) return path;

  try {
    void Promise.all(STALE_CACHES.map((name) => caches.delete(name)));
    const cache = await caches.open(CACHE_NAME);
    const cached = await cache.match(path);
    if (cached) {
      const blob = await audioBlob(cached);
      if (blob) return URL.createObjectURL(blob);
      await cache.delete(path);
    }

    const response = await fetch(path);
    const blob = await audioBlob(response.clone());
    if (blob) {
      await cache.put(path, response);
      return URL.createObjectURL(blob);
    }
  } catch {
    // Fallback to direct path on any error
  }
  return path;
}

/**
 * Invalidate all cached sounds. Call after upload/delete.
 */
export async function invalidateSoundCache(): Promise<void> {
  if (typeof window === "undefined" || !("caches" in window)) return;
  try {
    await caches.delete(CACHE_NAME);
  } catch {
    // silent
  }
}

/**
 * Invalidate a specific sound from cache.
 */
export async function invalidateCachedSound(path: string): Promise<void> {
  if (typeof window === "undefined" || !("caches" in window)) return;
  try {
    const cache = await caches.open(CACHE_NAME);
    await cache.delete(path);
  } catch {
    // silent
  }
}

const BUILT_IN_SOUNDS = new Set(["ringtone.wav", "caller_tune.wav", "ringback.wav", "busy_tone.wav"]);

/**
 * Where a ringtone / caller tune setting plays from: built-in sounds ship with
 * the app, uploaded ones are served by the Go API. Null for "none".
 */
export function soundUrl(name: string): string | null {
  if (!name || name === "none") return null;
  if (name.startsWith("/") || name.startsWith("blob:") || /^https?:/.test(name)) return name;
  return BUILT_IN_SOUNDS.has(name) ? `/sounds/${name}` : `${getGoApiBase()}/sounds/${encodeURIComponent(name)}`;
}

/**
 * Play a sound using cache. Returns the Audio element.
 */
export async function playCachedSound(path: string, loop = false, volume = 1): Promise<HTMLAudioElement> {
  const url = await getCachedSoundUrl(path);
  const audio = new Audio(url);
  audio.loop = loop;
  audio.volume = volume;
  await audio.play().catch(() => {});
  return audio;
}
