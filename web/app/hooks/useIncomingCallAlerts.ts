"use client";

import { useEffect } from "react";
import { CallDirection, CallStatus, type ActiveCall } from "../types";

/**
 * Requests desktop notification permission once on sign-in and flashes the
 * browser tab title + raises a notification while an inbound call is ringing.
 */
export function useIncomingCallAlerts(isAuthenticated: boolean, activeCall: ActiveCall | null) {
  useEffect(() => {
    if (!isAuthenticated || typeof Notification === "undefined") return;
    if (Notification.permission === "default") {
      Notification.requestPermission().catch(() => {});
    }
  }, [isAuthenticated]);

  useEffect(() => {
    const isIncoming =
      activeCall?.direction === CallDirection.Inbound &&
      activeCall?.status === CallStatus.Ringing;
    if (!isIncoming) return;

    const caller = activeCall.peerName || activeCall.peerExtension || "Someone";
    const originalTitle = document.title;

    let showCaller = true;
    const flash = () => {
      document.title = showCaller ? `Incoming: ${caller}…` : originalTitle;
      showCaller = !showCaller;
    };
    flash();
    const timer = window.setInterval(flash, 1000);

    let notification: Notification | undefined;
    if (
      typeof Notification !== "undefined" &&
      Notification.permission === "granted" &&
      document.visibilityState === "hidden"
    ) {
      try {
        notification = new Notification("Incoming call", {
          body: `${caller} is calling you`,
          tag: "incoming-call",
          icon: "/favicon.ico",
        });
        notification.onclick = () => {
          window.focus();
          notification?.close();
        };
      } catch {
        /* notifications unsupported */
      }
    }

    return () => {
      window.clearInterval(timer);
      document.title = originalTitle;
      notification?.close();
    };
  }, [activeCall?.direction, activeCall?.status, activeCall?.peerName, activeCall?.peerExtension]);
}
