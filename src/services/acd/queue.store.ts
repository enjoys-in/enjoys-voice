import { getRedis } from '../redis';

/**
 * Shared call-queue (ACD) state in Valkey, used by the Node SIP stack and the
 * Go call engine alike. The key layout and Lua scripts are mirrored in
 * server/internal/engine/acd; change both together.
 *
 *   acd:<queue>:agent:<ext>  HASH paused | activity | call | lease | idle_since | handled
 *   acd:<queue>:callers      HASH callId -> JSON caller
 *   acd:<queue>:rr           round-robin cursor (roster index)
 *
 * `activity` is idle, ringing or busy; ringing/busy only count until `lease`
 * (epoch ms), so a crashed engine cannot leave an agent stuck. Presence is not
 * stored: each engine passes the agents it sees registered.
 */
export const QUEUE_EVENTS_CHANNEL = 'voice:queue-events';

export const RING_LEASE_MS = 2 * 60_000;
export const BUSY_LEASE_MS = 8 * 60 * 60_000;
export const CALLER_TTL_MS = 8 * 60 * 60_000;

export type AgentActivity = 'idle' | 'ringing' | 'busy';

export interface StoredAgent {
  paused: boolean;
  activity: AgentActivity;
  idleSince: number;
  handled: number;
}

export interface StoredCaller {
  id: string;
  from: string;
  fromName: string;
  enqueuedAt: number;
  state: 'waiting' | 'ringing' | 'connected';
  agent?: string;
}

const CLAIM = `
local p, strategy, now, call, lease = ARGV[1], ARGV[2], tonumber(ARGV[3]), ARGV[4], tonumber(ARGV[5])
local n = tonumber(ARGV[6])
local ok = {}
for i = 7 + n, #ARGV do ok[ARGV[i]] = true end
local function idle(ext)
  if not ok[ext] then return nil end
  local a = redis.call('HMGET', p .. ':agent:' .. ext, 'paused', 'activity', 'lease', 'idle_since')
  if a[1] == '1' then return nil end
  if a[2] and a[2] ~= 'idle' and tonumber(a[3] or '0') > now then return nil end
  return tonumber(a[4] or '0')
end
local chosen
if strategy == 'round-robin' then
  local cur = tonumber(redis.call('GET', p .. ':rr') or '0')
  for i = 1, n do
    local idx = (cur + i) % n
    if idle(ARGV[7 + idx]) then
      chosen = ARGV[7 + idx]
      redis.call('SET', p .. ':rr', idx)
      break
    end
  end
else
  local best
  for i = 1, n do
    local ext = ARGV[6 + i]
    local since = idle(ext)
    if since then
      if strategy ~= 'longest-idle' then
        chosen = ext
        break
      end
      if best == nil or since < best then best, chosen = since, ext end
    end
  end
end
if not chosen then return false end
redis.call('HSET', p .. ':agent:' .. chosen, 'activity', 'ringing', 'call', call, 'lease', now + lease)
return chosen
`;

const RELEASE = `
if redis.call('HGET', KEYS[1], 'call') ~= ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'activity', 'idle', 'call', '', 'lease', 0, 'idle_since', ARGV[2])
return 1
`;

const CONNECT = `
if redis.call('HGET', KEYS[1], 'call') ~= ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'activity', 'busy', 'lease', ARGV[2])
redis.call('HINCRBY', KEYS[1], 'handled', 1)
return 1
`;

const PAUSE = `
if (redis.call('HGET', KEYS[1], 'paused') or '0') == ARGV[1] then return 0 end
redis.call('HSET', KEYS[1], 'paused', ARGV[1])
if ARGV[1] == '0' then
  local act = redis.call('HGET', KEYS[1], 'activity')
  if not act or act == 'idle' then redis.call('HSET', KEYS[1], 'idle_since', ARGV[2]) end
end
return 1
`;

const prefix = (queueId: string) => `acd:${queueId}`;
const agentKey = (queueId: string, ext: string) => `${prefix(queueId)}:agent:${ext}`;
const callersKey = (queueId: string) => `${prefix(queueId)}:callers`;

export class QueueStore {
  async publish(queueId: string): Promise<void> {
    const redis = await getRedis();
    await redis.publish(QUEUE_EVENTS_CHANNEL, queueId);
  }

  /**
   * Atomically pick the next free agent by strategy among `eligible` (online,
   * not yet tried) and mark them ringing for `callId`.
   */
  async claim(queueId: string, strategy: string, roster: string[], eligible: string[], callId: string): Promise<string | null> {
    if (roster.length === 0 || eligible.length === 0) return null;
    const redis = await getRedis();
    const out = await redis.eval(CLAIM, {
      keys: [],
      arguments: [prefix(queueId), strategy, String(Date.now()), callId, String(RING_LEASE_MS), String(roster.length), ...roster, ...eligible],
    });
    return typeof out === 'string' ? out : null;
  }

  /** Free the agent if they are still on `callId`. */
  async release(queueId: string, ext: string, callId: string): Promise<boolean> {
    const redis = await getRedis();
    return (await redis.eval(RELEASE, { keys: [agentKey(queueId, ext)], arguments: [callId, String(Date.now())] })) === 1;
  }

  async connect(queueId: string, ext: string, callId: string): Promise<boolean> {
    const redis = await getRedis();
    const until = String(Date.now() + BUSY_LEASE_MS);
    return (await redis.eval(CONNECT, { keys: [agentKey(queueId, ext)], arguments: [callId, until] })) === 1;
  }

  async setPaused(queueId: string, ext: string, paused: boolean): Promise<boolean> {
    const redis = await getRedis();
    return (await redis.eval(PAUSE, { keys: [agentKey(queueId, ext)], arguments: [paused ? '1' : '0', String(Date.now())] })) === 1;
  }

  async agents(queueId: string, roster: string[]): Promise<Map<string, StoredAgent>> {
    const redis = await getRedis();
    const now = Date.now();
    const rows = await Promise.all(roster.map((ext) => redis.hGetAll(agentKey(queueId, ext))));
    const out = new Map<string, StoredAgent>();
    roster.forEach((ext, i) => {
      const r = rows[i] as Record<string, string>;
      const live = r.activity && r.activity !== 'idle' && Number(r.lease || 0) > now;
      out.set(ext, {
        paused: r.paused === '1',
        activity: live ? (r.activity as AgentActivity) : 'idle',
        idleSince: Number(r.idle_since || 0),
        handled: Number(r.handled || 0),
      });
    });
    return out;
  }

  async putCaller(queueId: string, caller: StoredCaller): Promise<void> {
    const redis = await getRedis();
    await redis.hSet(callersKey(queueId), caller.id, JSON.stringify(caller));
  }

  async getCaller(queueId: string, callId: string): Promise<StoredCaller | undefined> {
    const redis = await getRedis();
    const raw = await redis.hGet(callersKey(queueId), callId);
    return raw ? parseCaller(raw) : undefined;
  }

  async removeCaller(queueId: string, callId: string): Promise<void> {
    const redis = await getRedis();
    await redis.hDel(callersKey(queueId), callId);
  }

  /** Callers in the queue; entries older than CALLER_TTL_MS are dropped. */
  async callers(queueId: string): Promise<StoredCaller[]> {
    const redis = await getRedis();
    const all = (await redis.hGetAll(callersKey(queueId))) as Record<string, string>;
    const now = Date.now();
    const out: StoredCaller[] = [];
    const stale: string[] = [];
    for (const [id, raw] of Object.entries(all)) {
      const c = parseCaller(raw);
      if (!c || now - c.enqueuedAt > CALLER_TTL_MS) stale.push(id);
      else out.push(c);
    }
    if (stale.length) await redis.hDel(callersKey(queueId), stale);
    return out.sort((a, b) => a.enqueuedAt - b.enqueuedAt);
  }
}

function parseCaller(raw: string): StoredCaller | undefined {
  try {
    return JSON.parse(raw) as StoredCaller;
  } catch {
    return undefined;
  }
}
