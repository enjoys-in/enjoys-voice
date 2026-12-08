"use client";

import { useEffect, useCallback } from "react";
import { useAuthStore, useSettingsStore } from "../stores";
import { goApi, type GoSettings, type GoSettingsInput } from "../lib/go-api";
import type { UserSettings } from "../types";

// Module-level flag: ensures settings are only fetched once across all instances
let settingsLoaded = false;

export function resetSettingsCache() {
  settingsLoaded = false;
}

const SAVE_FAILED = "Couldn't save that change. Check your connection and try again.";
// Typed fields save once the user pauses.
const TYPING_DELAY_MS = 600;
const timers = new Map<string, ReturnType<typeof setTimeout>>();

function debounce(key: string, fn: () => void) {
  clearTimeout(timers.get(key));
  timers.set(key, setTimeout(() => {
    timers.delete(key);
    fn();
  }, TYPING_DELAY_MS));
}

/** Settings the Go API stores per user, keyed by their store field. */
const SERVER_FIELDS = {
  soundsEnabled: "sounds_enabled",
  dtmfEnabled: "dtmf_enabled",
  callerTune: "caller_tune",
  ringtone: "ringtone",
  pstnEnabled: "pstn_enabled",
  pstnMobile: "pstn_mobile",
  pstnCountryCode: "pstn_country_code",
  recordingEnabled: "recording_enabled",
  voicemailEnabled: "voicemail_enabled",
  dnd: "dnd",
  notifyMissedPush: "notify_missed_push",
  notifyMissedEmail: "notify_missed_email",
  notifyVoicemailPush: "notify_vm_push",
  notifyVoicemailEmail: "notify_vm_email",
  notificationEmail: "notification_email",
} as const satisfies Partial<Record<keyof UserSettings, keyof GoSettingsInput>>;

type ServerField = keyof typeof SERVER_FIELDS;
export type SavedSettings = Partial<Pick<UserSettings, ServerField>>;

function fromServer(s: GoSettings): SavedSettings {
  return {
    soundsEnabled: s.sounds_enabled,
    dtmfEnabled: s.dtmf_enabled,
    callerTune: s.caller_tune || "caller_tune.wav",
    ringtone: s.ringtone || "ringtone.wav",
    pstnEnabled: s.pstn_enabled,
    pstnMobile: s.pstn_mobile || "",
    pstnCountryCode: s.pstn_country_code || "+91",
    recordingEnabled: s.recording_enabled,
    voicemailEnabled: s.voicemail_enabled,
    dnd: s.dnd,
    notifyMissedPush: s.notify_missed_push,
    notifyMissedEmail: s.notify_missed_email,
    notifyVoicemailPush: s.notify_vm_push,
    notifyVoicemailEmail: s.notify_vm_email,
    notificationEmail: s.notification_email || "",
  };
}

function toServer(patch: SavedSettings): GoSettingsInput {
  const out: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(patch)) {
    const field = SERVER_FIELDS[key as ServerField];
    if (field && value !== undefined) out[field] = value;
  }
  return out as GoSettingsInput;
}

/**
 * Loads the user's settings from the Go API and saves every change back.
 * Safe to call from multiple components — will only fetch once.
 */
export function useSettingsSync() {
  const { user } = useAuthStore();
  const { setSettings, setLoading, setSaveError } = useSettingsStore();

  const loadSettings = useCallback(async () => {
    if (!user) return;
    if (settingsLoaded) return;
    settingsLoaded = true;
    setLoading(true);
    try {
      const [blockRes, fwdRes, pstnFwdRes, settingsRes] = await Promise.all([
        goApi.getBlockedNumbers(user.extension),
        goApi.getForwarding(user.extension),
        goApi.getPstnForward(user.extension),
        goApi.getSettings(user.extension).catch(() => null),
      ]);
      setSettings({
        blockedNumbers: blockRes.blocked,
        forwarding: {
          busy: fwdRes.busy || undefined,
          noAnswer: fwdRes.noAnswer || undefined,
          unavailable: fwdRes.unavailable || undefined,
        },
        pstnForwardToBrowser: pstnFwdRes.enabled,
        pstnForwardTarget: pstnFwdRes.target || "",
        pstnForwardNumber: pstnFwdRes.number || "",
        ...(settingsRes ? fromServer(settingsRes) : {}),
      });
    } catch {
      settingsLoaded = false; // Allow retry on failure
    } finally {
      setLoading(false);
    }
  }, [user, setSettings, setLoading]);

  useEffect(() => {
    loadSettings();
  }, [loadSettings]);

  /**
   * Apply a change at once and save it. Switches revert when the save fails;
   * typed fields (typing: true) save after a pause and keep what was typed.
   */
  const saveSettings = useCallback(
    (patch: SavedSettings, opts: { typing?: boolean } = {}) => {
      if (!user) return;
      const before = useSettingsStore.getState().settings;
      const previous = Object.fromEntries(
        Object.keys(patch).map((k) => [k, before[k as ServerField]]),
      ) as SavedSettings;
      setSettings(patch);
      setSaveError(null);
      const save = () =>
        goApi.updateSettings(user.extension, toServer(patch)).catch(() => {
          if (!opts.typing) setSettings(previous);
          setSaveError(SAVE_FAILED);
        });
      if (opts.typing) debounce(Object.keys(patch).join(","), () => void save());
      else void save();
    },
    [user, setSettings, setSaveError],
  );

  const saveForwarding = useCallback(
    (type: "busy" | "noAnswer" | "unavailable", target: string | undefined) => {
      if (!user) return;
      setSaveError(null);
      debounce(`forwarding:${type}`, () => {
        goApi.setForwarding(user.extension, { type, target: target || null }).catch(() => setSaveError(SAVE_FAILED));
      });
    },
    [user, setSaveError],
  );

  const blockNumber = useCallback(
    async (number: string) => {
      if (!user) return;
      setSaveError(null);
      try {
        await goApi.blockNumber(user.extension, { number });
      } catch {
        useSettingsStore.getState().removeBlockedNumber(number);
        setSaveError(SAVE_FAILED);
      }
    },
    [user, setSaveError],
  );

  const unblockNumber = useCallback(
    async (number: string) => {
      if (!user) return;
      setSaveError(null);
      try {
        await goApi.unblockNumber(user.extension, number);
      } catch {
        useSettingsStore.getState().addBlockedNumber(number);
        setSaveError(SAVE_FAILED);
      }
    },
    [user, setSaveError],
  );

  /** Save Phone → Browser forwarding from the current store values. */
  const savePstnForward = useCallback(
    (opts: { typing?: boolean } = {}) => {
      if (!user) return;
      setSaveError(null);
      const save = () => {
        const s = useSettingsStore.getState().settings;
        goApi
          .setPstnForward(user.extension, {
            enabled: s.pstnForwardToBrowser,
            target: s.pstnForwardTarget ?? "",
            number: s.pstnForwardNumber ?? "",
          })
          .catch(() => setSaveError(SAVE_FAILED));
      };
      if (opts.typing) debounce("pstn-forward", save);
      else save();
    },
    [user, setSaveError],
  );

  return { loadSettings, saveSettings, saveForwarding, blockNumber, unblockNumber, savePstnForward };
}
