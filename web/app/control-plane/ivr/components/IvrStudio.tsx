/**
 * Reusable IVR Studio — manages flow list + full-canvas visual builder.
 * Embedded directly inside the main SaaS workspace AND the /control-plane/ivr route.
 */
"use client";

import { useState } from "react";
import { FlowList } from "./FlowList";
import { IvrBuilder } from "./IvrBuilder";
import { useBuilderStore } from "../store/builder.store";
import { ivrApi } from "../ivr.api";
import type { IvrTemplateId } from "../ivr.templates";

export function IvrStudio({
  onEditingChange,
}: {
  onEditingChange?: (editing: boolean) => void;
}) {
  const [editing, setEditing] = useState(false);
  const loadFlow = useBuilderStore((s) => s.loadFlow);
  const startNewFlow = useBuilderStore((s) => s.startNewFlow);
  const setReadOnly = useBuilderStore((s) => s.setReadOnly);
  const reset = useBuilderStore((s) => s.reset);

  const setMode = (next: boolean) => {
    setEditing(next);
    onEditingChange?.(next);
  };

  const openFlow = async (id: string) => {
    const flow = await ivrApi.getFlow(id);
    if (!flow) return;
    loadFlow(flow);
    setReadOnly(false);
    setMode(true);
  };

  const createFlow = (name: string, extension: string, templateId: IvrTemplateId) => {
    startNewFlow(name, extension, templateId);
    setReadOnly(false);
    setMode(true);
  };

  const back = () => {
    reset();
    setMode(false);
  };

  if (editing) return <IvrBuilder onBack={back} />;
  return <FlowList onOpen={(id) => void openFlow(id)} onCreate={createFlow} />;
}
