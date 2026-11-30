import { config } from '@/core';
import type { ConditionNodeData, IvrGraphEdge, IvrGraphNode, MenuNodeData, Prompt } from './flow.types';

/**
 * Bare filename or sounds-root-relative subpath as written by the Go upload
 * handler; `..` is rejected separately so nothing escapes the IVR sounds dir.
 */
const SAFE_AUDIO_FILE = /^[A-Za-z0-9._-]+(?:\/[A-Za-z0-9._-]+)*$/;


export function findStart(nodes: IvrGraphNode[]): IvrGraphNode | undefined {
  return nodes.find((n) => nodeKind(n) === 'start');
}

export function nodeKind(node: IvrGraphNode): string | undefined {
  return node?.data?.kind ?? node?.type;
}

/** Substitute ${var} placeholders; unknown vars are left intact unless a fallback is given. */
export function substituteVars(template: string, vars: Record<string, string>, fallback?: string): string {
  return template.replace(/\$\{(\w+)\}/g, (_m, k: string) => (k in vars ? vars[k] : fallback ?? `\${${k}}`));
}

/** Read a dot path (`data.items.0.name`) from parsed JSON. */
export function getPath(value: unknown, path: string): unknown {
  return path.split('.').filter(Boolean).reduce<unknown>(
    (cur, key) => (cur !== null && typeof cur === 'object' ? (cur as Record<string, unknown>)[key] : undefined),
    value,
  );
}

/** Flatten any JSON value into a flow variable string. */
export function toVarString(value: unknown): string {
  if (value === undefined || value === null) return '';
  return typeof value === 'object' ? JSON.stringify(value) : String(value);
}

/** First edge leaving `nodeId`, optionally filtered by sourceHandle. */
export function edgeFrom(
  edges: IvrGraphEdge[],
  nodeId: string,
  handle?: string,
): IvrGraphEdge | undefined {
  return edges.find(
    (e) => e.source === nodeId && (handle === undefined || (e.sourceHandle ?? undefined) === handle),
  );
}

export function resolveMenuTarget(
  menu: MenuNodeData,
  edges: IvrGraphEdge[],
  nodeId: string,
  digit: string,
): string | undefined {
  const option = (menu.options ?? []).find((o) => o.digit === digit);
  if (!option) return undefined;
  return edgeFrom(edges, nodeId, option.id)?.target;
}

export function evaluateCondition(
  data: ConditionNodeData,
  facts: { callerId: string; dialedNumber: string; lastDigit: string; digits: string; vars?: Record<string, string> },
  now: Date = new Date(),
): boolean {
  let subject = '';
  switch (data.variable) {
    case 'caller_id': subject = facts.callerId; break;
    case 'dialed_number': subject = facts.dialedNumber; break;
    case 'last_digit': subject = facts.lastDigit; break;
    case 'digits': subject = facts.digits; break;
    case 'time_of_day': subject = String(now.getHours()); break;
    case 'day_of_week': subject = String(now.getDay()); break;
    case 'custom': subject = facts.vars?.[data.customVariable ?? ''] ?? ''; break;
    default: return false;
  }

  const target = data.value ?? '';
  const ci = data.ignoreCase ?? false;
  const a = ci ? subject.toLowerCase() : subject;
  const b = ci ? target.toLowerCase() : target;

  switch (data.operator) {
    case 'eq': return a === b;
    case 'neq': return a !== b;
    case 'contains': return a.includes(b);
    case 'starts_with': return a.startsWith(b);
    case 'ends_with': return a.endsWith(b);
    case 'regex':
      try { return new RegExp(target, ci ? 'i' : '').test(subject); }
      catch { return false; }
    case 'in_range': {
      const [min, max] = target.split(',').map((s) => Number(s.trim()));
      const n = Number(subject);
      return Number.isFinite(n) && Number.isFinite(min) && Number.isFinite(max)
        && n >= min && n <= max;
    }
    default: return false;
  }
}

/** Render a prompt to a play()-able string (`say:<text>` or an absolute sound path), or null. */
export function renderPrompt(prompt?: Prompt): string | null {
  if (!prompt) return null;
  if (prompt.mode === 'audio') {
    const raw = (prompt.audioFile ?? '').trim();
    if (!raw) return null;
    const base = config.sounds.basePath.replace(/\/$/, '');
    if (raw.startsWith('system:')) {
      const file = raw.slice('system:'.length);
      if (!file || file.includes('..') || !SAFE_AUDIO_FILE.test(file)) return null;
      return `${base}/${file}`;
    }
    if (raw.includes('..') || !SAFE_AUDIO_FILE.test(raw)) return null;
    return `${base}/ivr/${raw}`;
  }
  const text = (prompt.text ?? '').trim();
  return text ? `say:${text}` : null;
}
