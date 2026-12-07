/**
 * Registry mapping IVR node kinds → their canvas renderer.
 * Defined once at module scope (React Flow requires a stable reference).
 */
import type { NodeTypes } from "@xyflow/react";
import { MenuNode } from "./MenuNode";
import { ConditionNode } from "./ConditionNode";
import { StandardNode } from "./StandardNode";
import { BranchNode } from "./BranchNode";

export const ivrNodeTypes = {
  start: StandardNode,
  menu: MenuNode,
  play: StandardNode,
  condition: ConditionNode,
  queue: BranchNode,
  transfer: BranchNode,
  voicemail: StandardNode,
  email: StandardNode,
  ai_agent: BranchNode,
  meeting_join: StandardNode,
  webhook: BranchNode,
  collect: BranchNode,
  set_variable: StandardNode,
  business_hours: BranchNode,
  goto_flow: BranchNode,
  conference_join: BranchNode,
  hangup: StandardNode,
} as unknown as NodeTypes;
