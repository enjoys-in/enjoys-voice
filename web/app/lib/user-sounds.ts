import { useSettingsStore } from "../stores";
import { SoundFile } from "../types";
import { soundUrl } from "./sound-cache";

/**
 * The file to play for a call tone under the user's sound settings: their
 * chosen ringtone / caller tune, or null when sounds are off or set to none.
 */
export function toneFor(src: string): string | null {
  const { soundsEnabled, ringtone, callerTune } = useSettingsStore.getState().settings;
  if (!soundsEnabled) return null;
  if (src === SoundFile.Ringtone) return soundUrl(ringtone);
  if (src === SoundFile.CallerTune) return soundUrl(callerTune);
  return src;
}
