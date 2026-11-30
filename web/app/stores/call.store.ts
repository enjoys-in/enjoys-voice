import { create } from "zustand";
import type { ActiveCall, ToneType } from "../types";
import { Tone } from "../types";

interface CallStore {
  activeCall: ActiveCall | null;
  currentTone: ToneType;
  muted: boolean;
  /** The call is on hold from this side (no audio either way). */
  held: boolean;
  speakerOn: boolean;

  startCall: (call: ActiveCall) => void;
  updateCall: (updates: Partial<ActiveCall>) => void;
  endCall: () => void;
  setTone: (tone: ToneType) => void;
  toggleMute: () => void;
  setHeld: (held: boolean) => void;
  toggleSpeaker: () => void;
}

export const useCallStore = create<CallStore>((set) => ({
  activeCall: null,
  currentTone: null,
  muted: false,
  held: false,
  speakerOn: false,

  startCall: (call) => set({ activeCall: call, currentTone: Tone.Dialing }),
  updateCall: (updates) =>
    set((state) => ({
      activeCall: state.activeCall ? { ...state.activeCall, ...updates } : null,
    })),
  endCall: () => set({ activeCall: null, currentTone: null, muted: false, held: false, speakerOn: false }),
  setTone: (tone) => set({ currentTone: tone }),
  toggleMute: () => set((s) => ({ muted: !s.muted })),
  setHeld: (held) => set({ held }),
  toggleSpeaker: () => set((s) => ({ speakerOn: !s.speakerOn })),
}));
