import { NodeRegistry } from './registry';
import type { NodeExecutor } from './node.types';
import { startNode } from './start.node';
import { playNode } from './play.node';
import { menuNode } from './menu.node';
import { conditionNode } from './condition.node';
import { transferNode } from './transfer.node';
import { voicemailNode } from './voicemail.node';
import { emailNode } from './email.node';
import { meetingJoinNode } from './meeting-join.node';
import { webhookNode } from './webhook.node';
import { collectNode } from './collect.node';
import { setVariableNode } from './set-variable.node';
import { businessHoursNode } from './business-hours.node';
import { gotoFlowNode } from './goto-flow.node';
import { aiAgentNode } from './ai-agent.node';
import { conferenceJoinNode } from './conference-join.node';
import { hangupNode } from './hangup.node';

/** Every node kind the runtime can execute. Add a new node here. */
export const builtinNodes: NodeExecutor<any>[] = [
  startNode,
  playNode,
  menuNode,
  conditionNode,
  transferNode,
  voicemailNode,
  emailNode,
  meetingJoinNode,
  webhookNode,
  collectNode,
  setVariableNode,
  businessHoursNode,
  gotoFlowNode,
  aiAgentNode,
  conferenceJoinNode,
  hangupNode,
];

export function createNodeRegistry(extra: NodeExecutor<any>[] = []): NodeRegistry {
  return new NodeRegistry().register(...builtinNodes, ...extra);
}

export { NodeRegistry };
export { defineNode, next, end } from './node.types';
export type { NodeExecutor, NodeOutcome } from './node.types';
