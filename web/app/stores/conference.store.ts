import { create } from "zustand";
import type { ConferenceRoom, ConferenceInvite } from "../types";

interface ConferenceStore {
  /** The conference room the user is currently in (live roster), if any. */
  room: ConferenceRoom | null;
  /** A pending incoming invitation awaiting accept/decline, if any. */
  invite: ConferenceInvite | null;
  /** Last control the server rejected (e.g. "Only the host can do that"). */
  error: string | null;
  /** Extension a warm transfer is handing the call to, until it completes. */
  transferTarget: string | null;

  setRoom: (room: ConferenceRoom | null) => void;
  setInvite: (invite: ConferenceInvite | null) => void;
  setError: (error: string | null) => void;
  setTransferTarget: (ext: string | null) => void;
  /** Clear everything (call ended / room closed). */
  clear: () => void;
}

export const useConferenceStore = create<ConferenceStore>((set) => ({
  room: null,
  invite: null,
  error: null,
  transferTarget: null,

  setRoom: (room) => set({ room }),
  setInvite: (invite) => set({ invite }),
  setError: (error) => set({ error }),
  setTransferTarget: (transferTarget) => set({ transferTarget }),
  clear: () => set({ room: null, invite: null, error: null, transferTarget: null }),
}));
