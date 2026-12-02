"use client";

import { useState, useEffect, useCallback, useRef, lazy, Suspense, useMemo } from "react";
import {
  Phone,
  Workflow,
  Waypoints,
  Bot,
  Clock,
  Users,
  Hash,
  Voicemail,
  Settings,
  Shield,
  LogOut,
} from "lucide-react";
import {
  useAuthStore,
  useCallStore,
  useVoicemailStore,
  useSettingsStore,
  useContactStore,
  useConferenceStore,
} from "../stores";
import { BottomNav, type TabId } from "./layout/BottomNav";
import { AppHeader } from "./layout/AppHeader";
import { WorkspaceShell, type NavGroup } from "./layout/WorkspaceShell";
import { LoginScreen } from "./screens/LoginScreen";
import { ActiveCallScreen } from "./screens/ActiveCallScreen";
import { IncomingConferenceSheet } from "./call/IncomingConferenceSheet";
import { SplashScreen } from "./SplashScreen";
import {
  ListScreenSkeleton,
  ContactsScreenSkeleton,
  SettingsScreenSkeleton,
} from "./screens/ScreenSkeletons";
import { useSipPhone } from "../hooks/useSipPhone";
import { useWebSocket } from "../hooks/useWebSocket";
import { useBrowserBridge } from "../hooks/useBrowserBridge";
import { useIncomingCallAlerts } from "../hooks/useIncomingCallAlerts";
import { goApi } from "../lib/go-api";
import { APP_VERSION } from "../lib/app-meta";
import { CallStatus, type ConferenceControl } from "../types";

const IvrStudio = lazy(() =>
  import("../control-plane/ivr/components/IvrStudio").then((m) => ({ default: m.IvrStudio })),
);
const RoutingTab = lazy(() =>
  import("../control-plane/components/RoutingTab").then((m) => ({ default: m.RoutingTab })),
);
const AiAgentsTab = lazy(() =>
  import("../control-plane/components/AiAgentsTab").then((m) => ({ default: m.AiAgentsTab })),
);
const CallsScreen = lazy(() =>
  import("./screens/CallsScreen").then((m) => ({ default: m.CallsScreen })),
);
const ContactsScreen = lazy(() =>
  import("./screens/ContactsScreen").then((m) => ({ default: m.ContactsScreen })),
);
const KeypadScreen = lazy(() =>
  import("./screens/KeypadScreen").then((m) => ({ default: m.KeypadScreen })),
);
const VoicemailScreen = lazy(() =>
  import("./screens/VoicemailScreen").then((m) => ({ default: m.VoicemailScreen })),
);
const SettingsScreen = lazy(() =>
  import("./screens/SettingsScreen").then((m) => ({ default: m.SettingsScreen })),
);

const TAB_TITLES: Record<TabId, string> = {
  ivr: "IVR Menus",
  routing: "Call Routing",
  aiagents: "AI Voice Agents",
  calls: "Call History",
  contacts: "Contacts",
  keypad: "Web Dialer",
  voicemail: "Voicemail",
  settings: "Settings",
};

const LIVE_STATUSES: CallStatus[] = [CallStatus.Dialing, CallStatus.Ringing, CallStatus.Connected];
/** An invite from someone you hung up with this recently is treated as a merge. */
const MERGE_WINDOW_MS = 15_000;

interface AppShellProps {
  initialExtension: string | null;
}

export function AppShell({ initialExtension }: AppShellProps) {
  const seeded = useRef(false);
  if (typeof window !== "undefined" && !seeded.current) {
    seeded.current = true;
    useAuthStore.getState().applyServerSession(initialExtension);
  }

  const [activeTab, setActiveTab] = useState<TabId>("ivr");
  const [visitedTabs, setVisitedTabs] = useState<Set<TabId>>(() => new Set(["ivr"]));
  const [ivrEditing, setIvrEditing] = useState(false);
  const [hydrated, setHydrated] = useState(false);

  const { isAuthenticated, user, sipConfig, setUser, setSipConfig, logout } = useAuthStore();
  const { activeCall } = useCallStore();
  const { settings } = useSettingsStore();
  const { fetchVoicemails, unreadCount } = useVoicemailStore();

  const {
    register,
    makeCall,
    joinTeamsMeeting,
    joinConference,
    hangUp,
    answer,
    setHold,
    sendDtmf,
    isRecording,
    startRecording,
    stopRecording,
  } = useSipPhone();
  const { connect, disconnect, onMessage, send: wsSend, lookup: wsLookup } = useWebSocket();
  const bridge = useBrowserBridge();

  useIncomingCallAlerts(isAuthenticated, activeCall);

  const handleTabChange = useCallback((tab: TabId) => {
    setActiveTab(tab);
    setVisitedTabs((prev) => (prev.has(tab) ? prev : new Set(prev).add(tab)));
  }, []);

  const recordingCallRef = useRef<{ callId: string; peer: string } | null>(null);
  const displayName = settings.displayName?.trim() || user?.name || user?.extension;

  const onCall = useCallback(
    async (target: string, targetName?: string) => {
      let name = targetName?.trim() || undefined;
      if (!name) name = useContactStore.getState().findContact(target)?.name || undefined;
      if (!name) name = (await wsLookup(target))?.name || undefined;
      makeCall(target, name);
    },
    [makeCall, wsLookup],
  );

  const onStartConference = useCallback(
    (targets: string[], name?: string, transferTarget?: string) => {
      const invite = Array.from(new Set(targets.map((t) => t.trim()).filter(Boolean)));
      wsSend({ type: "conference", action: "start", invite, name, transferTarget });
    },
    [wsSend],
  );

  /**
   * Hand the current 1:1 call to `target`. Warm: everyone meets in a room so
   * you can brief them, then you complete the transfer by leaving. Blind: the
   * server moves the other party into a room ringing `target`, and you drop.
   */
  const onTransfer = useCallback(
    (target: string, mode: "warm" | "blind") => {
      const call = useCallStore.getState().activeCall;
      if (!call || call.source === "conference") return;
      useConferenceStore.getState().setError(null);
      if (mode === "warm") {
        useConferenceStore.getState().setTransferTarget(target);
        onStartConference([call.peerExtension, target], undefined, target);
      } else {
        wsSend({ type: "conference", action: "transfer", peer: call.peerExtension, target });
      }
    },
    [onStartConference, wsSend],
  );

  const onAddParticipant = useCallback(
    (target: string) => {
      const call = useCallStore.getState().activeCall;
      if (call?.source === "conference") {
        const room = useConferenceStore.getState().room;
        if (room) wsSend({ type: "conference", action: "invite", roomId: room.roomId, target });
      } else if (call) {
        onStartConference([call.peerExtension, target]);
      }
    },
    [onStartConference, wsSend],
  );

  const onConferenceControl = useCallback(
    (control: ConferenceControl) => {
      const room = useConferenceStore.getState().room;
      if (!room) return;
      useConferenceStore.getState().setError(null);
      wsSend({ type: "conference", roomId: room.roomId, ...control });
    },
    [wsSend],
  );

  /** Dial into a room, hanging up whatever call is in progress first. */
  const enterConference = useCallback(
    (roomId: string, name?: string) => {
      const current = useCallStore.getState().activeCall;
      if (current && current.conferenceRoomId !== roomId) {
        hangUp().finally(() => joinConference(roomId, name));
      } else if (!current) {
        joinConference(roomId, name);
      }
    },
    [hangUp, joinConference],
  );

  const onAcceptConferenceInvite = useCallback(() => {
    const invite = useConferenceStore.getState().invite;
    if (!invite) return;
    useConferenceStore.getState().setInvite(null);
    enterConference(invite.roomId, invite.name);
  }, [enterConference]);

  // The last 1:1 peer and when that call ended (null while it's live): an
  // invite from them is the call being merged into a room, so join it directly.
  const lastPeerRef = useRef<{ ext: string; endedAt: number | null } | null>(null);
  useEffect(() => {
    const live = activeCall && activeCall.source !== "conference" && LIVE_STATUSES.includes(activeCall.status);
    if (live) lastPeerRef.current = { ext: activeCall.peerExtension, endedAt: null };
    else if (lastPeerRef.current?.endedAt === null) lastPeerRef.current.endedAt = Date.now();
  }, [activeCall]);

  const isMergeInvite = useCallback((from: string) => {
    const last = lastPeerRef.current;
    return !!last && last.ext === from && (last.endedAt === null || Date.now() - last.endedAt < MERGE_WINDOW_MS);
  }, []);

  const onDeclineConferenceInvite = useCallback(() => {
    const invite = useConferenceStore.getState().invite;
    if (invite) wsSend({ type: "conference", action: "decline", roomId: invite.roomId });
    useConferenceStore.getState().setInvite(null);
  }, [wsSend]);

  const refreshVoicemails = useCallback(
    (force = false) => {
      if (user?.extension) fetchVoicemails(user.extension, force);
    },
    [user?.extension, fetchVoicemails],
  );

  useEffect(() => {
    setHydrated(true);
  }, []);

  useEffect(() => {
    if (!hydrated || !isAuthenticated) return;
    let cancelled = false;
    goApi.auth
      .me()
      .then((me) => {
        if (cancelled) return;
        const { sipConfig: sip, ...profile } = me;
        setUser(profile);
        if (sip) setSipConfig({ ...sip, password: sip.password ?? profile.extension });
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [hydrated, isAuthenticated, setUser, setSipConfig]);

  const finishRecording = useCallback(async () => {
    const info = recordingCallRef.current;
    recordingCallRef.current = null;
    const rec = await stopRecording();
    if (!info) return;
    wsSend({ type: "recording", action: "stop", callId: info.callId, peer: info.peer });
    if (rec) {
      const reader = new FileReader();
      reader.onloadend = () => {
        const data = (reader.result as string).split(",")[1] || "";
        wsSend({ type: "recording", action: "save", callId: info.callId, ext: rec.ext, mime: rec.mime, data });
      };
      reader.readAsDataURL(rec.blob);
    }
  }, [stopRecording, wsSend]);

  const handleToggleRecording = useCallback(async () => {
    if (!activeCall) return;
    if (isRecording) {
      await finishRecording();
    } else if (startRecording()) {
      recordingCallRef.current = { callId: activeCall.callId, peer: activeCall.peerExtension };
      wsSend({ type: "recording", action: "start", callId: activeCall.callId, peer: activeCall.peerExtension });
    }
  }, [activeCall, isRecording, startRecording, finishRecording, wsSend]);

  const handleHangUp = useCallback(async () => {
    if (isRecording) await finishRecording();
    hangUp();
  }, [isRecording, finishRecording, hangUp]);

  useEffect(() => {
    const ended =
      !activeCall ||
      activeCall.status === CallStatus.Ended ||
      activeCall.status === CallStatus.Declined ||
      activeCall.status === CallStatus.NoAnswer ||
      activeCall.status === CallStatus.Blocked;
    if (isRecording && ended) void finishRecording();
  }, [activeCall, isRecording, finishRecording]);

  // "Record all calls": start recording once per call when it connects; a
  // manual stop isn't undone.
  const autoRecordedRef = useRef<string | null>(null);
  useEffect(() => {
    if (!settings.recordingEnabled || !activeCall || activeCall.status !== CallStatus.Connected) return;
    if (isRecording || autoRecordedRef.current === activeCall.callId) return;
    autoRecordedRef.current = activeCall.callId;
    if (startRecording()) {
      recordingCallRef.current = { callId: activeCall.callId, peer: activeCall.peerExtension };
      wsSend({ type: "recording", action: "start", callId: activeCall.callId, peer: activeCall.peerExtension });
    }
  }, [settings.recordingEnabled, activeCall, isRecording, startRecording, wsSend]);

  useEffect(() => {
    if (isAuthenticated && user && sipConfig?.password) {
      connect(user.extension);
      register(user.extension, sipConfig.password, sipConfig.sipWsUrl, sipConfig.domain, displayName);
      refreshVoicemails();
    }
    return () => disconnect();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAuthenticated, user?.extension, sipConfig?.sipWsUrl, sipConfig?.password]);

  useEffect(() => {
    return onMessage((msg) => {
      if (msg.type === "call_event" && (msg.event === "voicemail" || msg.event === "voicemail_transcribed")) {
        refreshVoicemails(true);
      }
    });
  }, [onMessage, refreshVoicemails]);

  useEffect(() => {
    return onMessage((msg) => {
      if (msg.type !== "conference_event") return;
      const store = useConferenceStore.getState();
      if (msg.event === "created") {
        store.setRoom(msg.room);
        enterConference(msg.roomId, msg.room?.name);
      } else if (msg.event === "invited") {
        if (isMergeInvite(msg.from)) enterConference(msg.roomId, msg.name);
        else store.setInvite({ roomId: msg.roomId, name: msg.name, from: msg.from, fromName: msg.fromName, note: msg.note });
      } else if (msg.event === "transfer_started") {
        hangUp();
      } else if (msg.event === "invite_cancelled") {
        if (store.invite?.roomId === msg.roomId) store.setInvite(null);
      } else if (msg.event === "roster") {
        if (!store.room || store.room.roomId === msg.roomId) store.setRoom(msg.room);
      } else if (msg.event === "closed") {
        if (store.room?.roomId === msg.roomId) store.setRoom(null);
        if (store.invite?.roomId === msg.roomId) store.setInvite(null);
      } else if (msg.event === "error") {
        store.setError(msg.message);
      }
    });
  }, [onMessage, enterConference, isMergeInvite, hangUp]);

  const wasConferenceRef = useRef(false);
  useEffect(() => {
    const inConf = activeCall?.source === "conference";
    if (inConf) wasConferenceRef.current = true;
    else if (wasConferenceRef.current && !activeCall) {
      wasConferenceRef.current = false;
      useConferenceStore.getState().clear();
    }
  }, [activeCall, activeCall?.source]);

  useEffect(() => {
    if (isAuthenticated && user && settings.pstnForwardToBrowser) {
      bridge.connect(user.extension);
    } else {
      bridge.disconnect();
    }
    return () => bridge.disconnect();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAuthenticated, user?.extension, settings.pstnForwardToBrowser]);

  const prevDisplayNameRef = useRef(displayName);
  useEffect(() => {
    if (prevDisplayNameRef.current === displayName) return;
    prevDisplayNameRef.current = displayName;
    if (isAuthenticated && user && sipConfig?.password) {
      register(user.extension, sipConfig.password, sipConfig.sipWsUrl, sipConfig.domain, displayName);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [displayName]);

  const vmUnread = unreadCount();
  const callIsBridge = activeCall?.source === "bridge";

  const navGroups: NavGroup[] = useMemo(
    () => [
      {
        title: "Build & Automate",
        items: [
          { id: "ivr", label: "IVR Menus", icon: Workflow },
          { id: "routing", label: "Call Routing", icon: Waypoints },
          { id: "aiagents", label: "AI Agents", icon: Bot },
        ],
      },
      {
        title: "Voice & Softphone",
        items: [
          { id: "calls", label: "Call History", icon: Clock },
          { id: "keypad", label: "Web Dialer", icon: Hash },
          { id: "contacts", label: "Contacts", icon: Users },
          { id: "voicemail", label: "Voicemail", icon: Voicemail, badge: vmUnread > 9 ? "9+" : vmUnread },
        ],
      },
      {
        title: "Workspace",
        items: [
          { id: "settings", label: "Settings", icon: Settings },
          { id: "control-plane", label: "Control Plane", icon: Shield, href: "/control-plane" },
        ],
      },
    ],
    [vmUnread],
  );

  if (!hydrated) return <SplashScreen />;
  if (!isAuthenticated) return <LoginScreen />;

  const fullBleed = activeTab === "ivr" && ivrEditing;

  return (
    <WorkspaceShell
      groups={navGroups}
      activeId={activeTab}
      onSelect={(id) => {
        if (id !== "control-plane") handleTabChange(id as TabId);
      }}
      title={TAB_TITLES[activeTab]}
      fullBleed={fullBleed}
      headerRight={<AppHeader onQuickDial={() => handleTabChange("keypad")} />}
      bottomNav={<BottomNav activeTab={activeTab} onTabChange={handleTabChange} voicemailUnread={vmUnread} />}
      footer={
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={logout}
            className="flex flex-1 items-center gap-2 rounded-lg px-2.5 py-2 text-xs text-muted-foreground transition-colors hover:bg-sidebar-accent/50 hover:text-foreground"
          >
            <LogOut className="h-3.5 w-3.5" />
            Sign Out
          </button>
          <span className="px-2 font-mono text-[10px] text-muted-foreground/70">v{APP_VERSION}</span>
        </div>
      }
    >
      {activeCall && activeCall.status !== "ended" && (
        <ActiveCallScreen
          onHangUp={callIsBridge ? bridge.hangup : handleHangUp}
          onAnswer={callIsBridge ? bridge.answer : answer}
          onSendDtmf={callIsBridge ? () => {} : sendDtmf}
          onToggleRecording={callIsBridge ? () => {} : handleToggleRecording}
          onSetHold={callIsBridge ? undefined : setHold}
          isRecording={callIsBridge ? false : isRecording}
          onAddParticipant={callIsBridge ? undefined : onAddParticipant}
          onConferenceControl={onConferenceControl}
          onTransfer={callIsBridge ? undefined : onTransfer}
          selfExtension={user?.extension}
        />
      )}

      <IncomingConferenceSheet
        onAccept={onAcceptConferenceInvite}
        onDecline={onDeclineConferenceInvite}
      />

      {visitedTabs.has("ivr") && (
        <div className={activeTab === "ivr" ? (fullBleed ? "flex h-full min-h-0 flex-1 flex-col" : "") : "hidden"}>
          <Suspense fallback={<ListScreenSkeleton />}>
            <IvrStudio onEditingChange={setIvrEditing} />
          </Suspense>
        </div>
      )}

      {visitedTabs.has("routing") && (
        <div className={activeTab === "routing" ? "w-full p-4 sm:p-6" : "hidden"}>
          <Suspense fallback={<ListScreenSkeleton />}>
            <RoutingTab />
          </Suspense>
        </div>
      )}

      {visitedTabs.has("aiagents") && (
        <div className={activeTab === "aiagents" ? "w-full p-4 sm:p-6" : "hidden"}>
          <Suspense fallback={<ListScreenSkeleton />}>
            <AiAgentsTab />
          </Suspense>
        </div>
      )}

      {visitedTabs.has("calls") && (
        <div className={activeTab === "calls" ? "" : "hidden"}>
          <Suspense fallback={<ListScreenSkeleton />}>
            <CallsScreen onCall={onCall} />
          </Suspense>
        </div>
      )}

      {visitedTabs.has("contacts") && (
        <div className={activeTab === "contacts" ? "" : "hidden"}>
          <Suspense fallback={<ContactsScreenSkeleton />}>
            <ContactsScreen onCall={onCall} />
          </Suspense>
        </div>
      )}

      {visitedTabs.has("keypad") && (
        <div className={activeTab === "keypad" ? "h-full" : "hidden"}>
          <Suspense fallback={null}>
            <KeypadScreen
              onCall={onCall}
              onJoinTeams={joinTeamsMeeting}
              onStartConference={(ext) => onStartConference([ext])}
              active={activeTab === "keypad"}
            />
          </Suspense>
        </div>
      )}

      {visitedTabs.has("voicemail") && (
        <div className={activeTab === "voicemail" ? "" : "hidden"}>
          <Suspense fallback={<ListScreenSkeleton />}>
            <VoicemailScreen onCall={onCall} />
          </Suspense>
        </div>
      )}

      {visitedTabs.has("settings") && (
        <div className={activeTab === "settings" ? "" : "hidden"}>
          <Suspense fallback={<SettingsScreenSkeleton />}>
            <SettingsScreen />
          </Suspense>
        </div>
      )}

      {!fullBleed && activeTab !== "keypad" && !(activeCall && activeCall.status !== "ended") && (
        <button
          type="button"
          onClick={() => handleTabChange("keypad")}
          title="Open Web Dialer"
          className="fixed right-5 bottom-20 z-30 flex h-13 w-13 items-center justify-center rounded-full bg-success text-white shadow-lg shadow-success/30 transition-transform hover:scale-105 hover:bg-success/90 active:scale-95 lg:bottom-6"
        >
          <Phone className="h-5 w-5" />
        </button>
      )}
    </WorkspaceShell>
  );
}
