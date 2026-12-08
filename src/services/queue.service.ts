import { EventEmitter } from 'events';
import { createRedisConnection, type RedisConnection } from './redis';
import { QueueStore, QUEUE_EVENTS_CHANNEL, type StoredAgent } from './acd';

/**
 * Agent availability within a call queue.
 *  - offline:   not SIP-registered, so cannot take calls.
 *  - available: registered, idle, and not paused — eligible to be rung.
 *  - ringing:   currently being offered a waiting caller.
 *  - busy:      bridged to a caller from this queue.
 *  - paused:    registered but opted out (ACD "not ready"); skipped by routing.
 */
export type QueueAgentState = 'offline' | 'available' | 'ringing' | 'busy' | 'paused';

/** State of a caller waiting in (or connected through) a queue. */
export type QueueCallerState = 'waiting' | 'ringing' | 'connected';

/** Distribution order when more than one agent is available. */
export type QueueStrategy = 'longest-idle' | 'round-robin' | 'sequential';

/** Serializable agent shape pushed to clients over WebSocket. */
export interface QueueAgentSnapshot {
  extension: string;
  name: string;
  state: QueueAgentState;
  paused: boolean;
  callsHandled: number;
}

/** Serializable caller shape pushed to clients over WebSocket. */
export interface QueueCallerSnapshot {
  id: string;
  from: string;
  fromName: string;
  state: QueueCallerState;
  agent?: string;
  /** Seconds the caller has been waiting (at snapshot time). */
  waitingSecs: number;
}

/** Serializable queue snapshot pushed to clients over WebSocket. */
export interface QueueSnapshot {
  id: string;
  name: string;
  strategy: QueueStrategy;
  agents: QueueAgentSnapshot[];
  callers: QueueCallerSnapshot[];
  stats: {
    waiting: number;
    connected: number;
    agentsAvailable: number;
    agentsTotal: number;
    longestWaitSecs: number;
  };
}

export interface QueueDefinition {
  id: string;
  name: string;
  agents: string[];
  strategy: string;
}

/** A configured queue: its roster in distribution order. */
export interface QueueInfo {
  id: string;
  name: string;
  strategy: QueueStrategy;
  agents: string[];
}

/**
 * Call queues (ACD). Queues and rosters come from config; live state (agent
 * pause/ringing/busy, waiting callers) is shared in Valkey with the Go call
 * engine through QueueStore, and every change is announced on a pub/sub
 * channel so each instance re-broadcasts the snapshot to its dashboards.
 * Agent presence is this instance's view of SIP registrations.
 *
 * Emits:
 *  - 'updated' (queueId): the queue changed — re-broadcast its snapshot.
 */
export class QueueService extends EventEmitter {
  private queues = new Map<string, QueueInfo>();
  private isRegistered: (ext: string) => boolean = () => false;
  private nameOf: (ext: string) => string | undefined = () => undefined;
  private events: RedisConnection | null = null;

  constructor(definitions: QueueDefinition[] = [], private readonly store = new QueueStore()) {
    super();
    for (const def of definitions) {
      this.queues.set(def.id, {
        id: def.id,
        name: def.name,
        strategy: normalizeStrategy(def.strategy),
        agents: [...def.agents],
      });
    }
  }

  /** Supply presence (db.isRegistered) and display-name resolvers. */
  setPresenceProvider(fn: (ext: string) => boolean, nameOf?: (ext: string) => string | undefined): void {
    this.isRegistered = fn;
    if (nameOf) this.nameOf = nameOf;
  }

  /** Subscribe to queue changes made by any engine instance. */
  async start(): Promise<void> {
    if (this.queues.size === 0) return;
    const conn = await createRedisConnection('queue-events');
    await conn.subscribe(QUEUE_EVENTS_CHANNEL, (queueId) => {
      if (this.queues.has(queueId)) this.emit('updated', queueId);
    });
    this.events = conn;
  }

  async stop(): Promise<void> {
    const conn = this.events;
    this.events = null;
    try {
      await conn?.quit();
    } catch {
      /* already closed */
    }
  }

  /** A registration changed: agents may have come online or gone offline. */
  syncPresence(): void {
    for (const id of this.queues.keys()) this.changed(id);
  }

  getQueue(id: string): QueueInfo | undefined {
    return this.queues.get(id);
  }

  list(): QueueInfo[] {
    return Array.from(this.queues.values());
  }

  /** Queue ids the given extension is an agent of. */
  queuesForAgent(ext: string): string[] {
    return this.list().filter((q) => q.agents.includes(ext)).map((q) => q.id);
  }

  /**
   * Live agent availability: `online` 0 means nobody can ever answer (play
   * "no agents online"); online but none available means everyone is busy or
   * paused right now (the caller can wait).
   */
  async agentAvailability(queueId: string): Promise<{ online: number; available: number; total: number }> {
    const queue = this.queues.get(queueId);
    if (!queue) return { online: 0, available: 0, total: 0 };
    const agents = await this.store.agents(queueId, queue.agents);
    let online = 0;
    let available = 0;
    for (const ext of queue.agents) {
      const state = this.stateOf(ext, agents.get(ext));
      if (state !== 'offline') online += 1;
      if (state === 'available') available += 1;
    }
    return { online, available, total: queue.agents.length };
  }

  // ─── Caller lifecycle (driven from the SIP/media path) ───────────────

  async enqueue(queueId: string, callId: string, from: string, fromName: string): Promise<void> {
    if (!this.queues.has(queueId)) return;
    await this.store.putCaller(queueId, { id: callId, from, fromName: fromName || from, enqueuedAt: Date.now(), state: 'waiting' });
    this.changed(queueId);
  }

  /**
   * Claim the next agent to ring for a caller, by the queue's strategy:
   * longest-idle, round-robin or sequential. The agent is marked ringing
   * atomically, so no other engine can offer them a call meanwhile.
   */
  async nextAvailableAgent(queueId: string, exclude: Set<string>, callId: string): Promise<{ extension: string; name: string } | undefined> {
    const queue = this.queues.get(queueId);
    if (!queue) return undefined;
    const eligible = queue.agents.filter((ext) => !exclude.has(ext) && this.isRegistered(ext));
    const ext = await this.store.claim(queueId, queue.strategy, queue.agents, eligible, callId);
    if (!ext) return undefined;
    this.changed(queueId);
    return { extension: ext, name: this.nameOf(ext) || ext };
  }

  async markCallerRinging(queueId: string, callId: string, agentExt: string): Promise<void> {
    await this.updateCaller(queueId, callId, { state: 'ringing', agent: agentExt });
  }

  /** The agent declined / didn't answer: free them and put the caller back to waiting. */
  async releaseRing(queueId: string, callId: string, agentExt: string): Promise<void> {
    await this.store.release(queueId, agentExt, callId);
    const caller = await this.store.getCaller(queueId, callId);
    if (caller && caller.agent === agentExt) {
      await this.store.putCaller(queueId, { ...caller, state: 'waiting', agent: undefined });
    }
    this.changed(queueId);
  }

  async markCallerConnected(queueId: string, callId: string, agentExt: string): Promise<void> {
    await this.store.connect(queueId, agentExt, callId);
    await this.updateCaller(queueId, callId, { state: 'connected', agent: agentExt });
  }

  /** Remove a caller and free the agent that served them. */
  async dequeue(queueId: string, callId: string): Promise<void> {
    const caller = await this.store.getCaller(queueId, callId);
    if (!caller) return;
    await this.store.removeCaller(queueId, callId);
    if (caller.agent) await this.store.release(queueId, caller.agent, callId);
    this.changed(queueId);
  }

  // ─── Agent controls (driven from the signaling/WS path) ──────────────

  /** Set an agent's paused (ACD not-ready) flag for one queue. Returns true if it changed. */
  async setAgentPaused(queueId: string, ext: string, paused: boolean): Promise<boolean> {
    if (!this.queues.get(queueId)?.agents.includes(ext)) return false;
    const changed = await this.store.setPaused(queueId, ext, paused);
    if (changed) this.changed(queueId);
    return changed;
  }

  /** Toggle pause across every queue the agent belongs to. Returns affected ids. */
  async setAgentPausedAll(ext: string, paused: boolean): Promise<string[]> {
    const ids = this.queuesForAgent(ext);
    const changed = await Promise.all(ids.map((id) => this.setAgentPaused(id, ext, paused)));
    return ids.filter((_, i) => changed[i]);
  }

  // ─── Snapshots ───────────────────────────────────────────────────────

  async snapshot(queueId: string): Promise<QueueSnapshot | undefined> {
    const queue = this.queues.get(queueId);
    if (!queue) return undefined;
    const [stored, waiting] = await Promise.all([
      this.store.agents(queueId, queue.agents),
      this.store.callers(queueId),
    ]);
    const now = Date.now();
    const callers = waiting.map((c) => ({
      id: c.id,
      from: c.from,
      fromName: c.fromName,
      state: c.state,
      agent: c.agent,
      waitingSecs: Math.max(0, Math.round((now - c.enqueuedAt) / 1000)),
    }));
    const agents = queue.agents.map((ext) => {
      const a = stored.get(ext);
      return {
        extension: ext,
        name: this.nameOf(ext) || ext,
        state: this.stateOf(ext, a),
        paused: !!a?.paused,
        callsHandled: a?.handled ?? 0,
      };
    });
    return {
      id: queue.id,
      name: queue.name,
      strategy: queue.strategy,
      agents,
      callers,
      stats: {
        waiting: callers.filter((c) => c.state !== 'connected').length,
        connected: callers.filter((c) => c.state === 'connected').length,
        agentsAvailable: agents.filter((a) => a.state === 'available').length,
        agentsTotal: agents.length,
        longestWaitSecs: callers
          .filter((c) => c.state !== 'connected')
          .reduce((max, c) => Math.max(max, c.waitingSecs), 0),
      },
    };
  }

  /** All queue snapshots (for an initial dashboard paint). */
  async snapshotAll(): Promise<QueueSnapshot[]> {
    const all = await Promise.all(Array.from(this.queues.keys()).map((id) => this.snapshot(id)));
    return all.filter((s): s is QueueSnapshot => !!s);
  }

  private stateOf(ext: string, a: StoredAgent | undefined): QueueAgentState {
    if (!this.isRegistered(ext)) return 'offline';
    if (a && a.activity !== 'idle') return a.activity;
    if (a?.paused) return 'paused';
    return 'available';
  }

  private async updateCaller(queueId: string, callId: string, patch: Partial<{ state: QueueCallerState; agent: string }>): Promise<void> {
    const caller = await this.store.getCaller(queueId, callId);
    if (!caller) return;
    await this.store.putCaller(queueId, { ...caller, ...patch });
    this.changed(queueId);
  }

  private changed(queueId: string): void {
    this.store.publish(queueId).catch((err: any) =>
      console.warn(`⚠️  queue ${queueId}: change not published (${err?.message})`),
    );
  }
}

function normalizeStrategy(s: string): QueueStrategy {
  return s === 'round-robin' || s === 'sequential' ? s : 'longest-idle';
}
