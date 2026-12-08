import { getRedis } from '../redis';

/**
 * Shared conference-room state in Valkey, used by the Node SIP stack and the
 * Go call engine alike. The key layout and Lua scripts are mirrored in
 * server/internal/engine/rooms; change both together.
 *
 *   conf:rooms                SET of live room ids
 *   conf:room:<id>            HASH id | name | host | createdAt | locked | recording | pin
 *   conf:room:<id>:members    HASH extension -> JSON member
 *
 * Every membership change runs as one script, so closing an empty room and
 * handing the host role over happen atomically whichever engine triggers them.
 */
export const ROOM_EVENTS_CHANNEL = 'voice:conference-events';

export type RoomEventType = 'updated' | 'closed' | 'invited' | 'invite_ended' | 'member_joined' | 'member_left';

export interface RoomEvent {
  type: RoomEventType;
  roomId: string;
  ext?: string;
}

export interface StoredMember {
  extension: string;
  name: string;
  state: 'invited' | 'ringing' | 'joined' | 'left';
  joinedAt?: number;
  muted: boolean;
  deaf: boolean;
  isHost: boolean;
  memberId?: string;
  invitedBy?: { extension: string; name: string } | null;
  note?: string;
}

export interface StoredRoom {
  id: string;
  name: string;
  host: string;
  createdAt: number;
  locked: boolean;
  recording: string;
  pin: string;
  members: StoredMember[];
}

/** markLeft outcome: the member was gone already, left, or left and closed the room. */
export type LeaveResult = 'none' | 'left' | 'closed';

const CREATE = `
if redis.call('SADD', KEYS[3], ARGV[1]) == 0 then return 0 end
redis.call('HSET', KEYS[1], 'id', ARGV[1], 'name', ARGV[2], 'host', ARGV[3], 'createdAt', ARGV[4], 'locked', '0', 'recording', '', 'pin', ARGV[5])
redis.call('HSET', KEYS[2], ARGV[3], ARGV[6])
return 1
`;

const INVITE = `
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
local raw = redis.call('HGET', KEYS[2], ARGV[1])
local old = raw and cjson.decode(raw) or nil
if old and old.state == 'joined' then return 0 end
local asHost = ARGV[5] == '1'
local m = {extension = ARGV[1], name = ARGV[2], state = 'invited', muted = false, deaf = false, isHost = asHost}
if old then
  m.muted = old.muted == true
  m.deaf = old.deaf == true
  m.isHost = asHost or old.isHost == true
end
if ARGV[3] ~= '' then m.invitedBy = cjson.decode(ARGV[3]) end
if ARGV[4] ~= '' then m.note = ARGV[4] end
if asHost then
  local all = redis.call('HGETALL', KEYS[2])
  for i = 1, #all, 2 do
    local other = cjson.decode(all[i + 1])
    if other.isHost then
      other.isHost = false
      redis.call('HSET', KEYS[2], all[i], cjson.encode(other))
    end
  end
  redis.call('HSET', KEYS[1], 'host', ARGV[1])
end
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`;

const RINGING = `
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if not raw then return 0 end
local m = cjson.decode(raw)
if m.state == 'joined' then return 0 end
m.state = 'ringing'
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`;

const GUEST = `
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if raw and cjson.decode(raw).state == 'joined' then return 0 end
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode({extension = ARGV[1], name = ARGV[2], state = 'ringing', muted = false, deaf = false, isHost = false}))
return 1
`;

const JOINED = `
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
local raw = redis.call('HGET', KEYS[2], ARGV[1])
local old = raw and cjson.decode(raw) or nil
local m = {extension = ARGV[1], state = 'joined', joinedAt = tonumber(ARGV[4]), muted = false, deaf = false}
m.name = ARGV[2]
if m.name == '' then m.name = (old and old.name) or ARGV[1] end
if old then m.isHost = old.isHost == true else m.isHost = redis.call('HLEN', KEYS[2]) == 0 end
if ARGV[3] ~= '' then m.memberId = ARGV[3] end
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`;

const LEFT = `
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if not raw then return 0 end
if ARGV[2] == '1' and cjson.decode(raw).state ~= 'invited' then return 0 end
redis.call('HDEL', KEYS[2], ARGV[1])
local all = redis.call('HGETALL', KEYS[2])
local active, best, bestAt = false, nil, nil
for i = 2, #all, 2 do
  local m = cjson.decode(all[i])
  if m.state == 'joined' or m.state == 'ringing' or m.isHost == true then active = true end
  if m.state == 'joined' and (bestAt == nil or (m.joinedAt or 0) < bestAt) then best, bestAt = m, (m.joinedAt or 0) end
end
if not active then
  redis.call('DEL', KEYS[1], KEYS[2])
  redis.call('SREM', KEYS[3], ARGV[3])
  return 2
end
if redis.call('HGET', KEYS[1], 'host') == ARGV[1] and best then
  best.isHost = true
  redis.call('HSET', KEYS[2], best.extension, cjson.encode(best))
  redis.call('HSET', KEYS[1], 'host', best.extension)
end
return 1
`;

const FLAG = `
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if not raw then return 0 end
local m = cjson.decode(raw)
m[ARGV[2]] = ARGV[3] == '1'
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(m))
return 1
`;

const ROOM_SET = `
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
return 1
`;

const ROOMS_KEY = 'conf:rooms';
const roomKey = (id: string) => `conf:room:${id}`;
const membersKey = (id: string) => `${roomKey(id)}:members`;

export class RoomStore {
  async publish(event: RoomEvent): Promise<void> {
    const redis = await getRedis();
    await redis.publish(ROOM_EVENTS_CHANNEL, JSON.stringify(event));
  }

  /** Create a room with its host; false if the id is already taken. */
  async create(room: { id: string; name: string; host: string; createdAt: number; pin: string }, host: StoredMember): Promise<boolean> {
    return (await this.run(CREATE, room.id, [room.id, room.name, room.host, String(room.createdAt), room.pin, JSON.stringify(host)], true)) === 1;
  }

  async get(id: string): Promise<StoredRoom | undefined> {
    const redis = await getRedis();
    const [hash, members] = await Promise.all([
      redis.hGetAll(roomKey(id)) as Promise<Record<string, string>>,
      redis.hGetAll(membersKey(id)) as Promise<Record<string, string>>,
    ]);
    if (!hash.id) return undefined;
    const list: StoredMember[] = [];
    for (const raw of Object.values(members)) {
      try {
        list.push(JSON.parse(raw) as StoredMember);
      } catch {
        /* skip a corrupt entry */
      }
    }
    return {
      id: hash.id,
      name: hash.name,
      host: hash.host,
      createdAt: Number(hash.createdAt || 0),
      locked: hash.locked === '1',
      recording: hash.recording || '',
      pin: hash.pin,
      members: list,
    };
  }

  async ids(): Promise<string[]> {
    const redis = await getRedis();
    return redis.sMembers(ROOMS_KEY);
  }

  async invite(id: string, ext: string, name: string, invitedBy: StoredMember['invitedBy'], note: string, asHost: boolean): Promise<boolean> {
    return (await this.run(INVITE, id, [ext, name, invitedBy ? JSON.stringify(invitedBy) : '', note, asHost ? '1' : '0'])) === 1;
  }

  async ringing(id: string, ext: string): Promise<boolean> {
    return (await this.run(RINGING, id, [ext])) === 1;
  }

  async guest(id: string, key: string, name: string): Promise<boolean> {
    return (await this.run(GUEST, id, [key, name])) === 1;
  }

  async joined(id: string, ext: string, name: string, memberId: string): Promise<boolean> {
    return (await this.run(JOINED, id, [ext, name, memberId, String(Date.now())])) === 1;
  }

  /** Remove a member (only while still invited when `onlyInvited`). */
  async left(id: string, ext: string, onlyInvited = false): Promise<LeaveResult> {
    const out = await this.run(LEFT, id, [ext, onlyInvited ? '1' : '0', id], true);
    return out === 2 ? 'closed' : out === 1 ? 'left' : 'none';
  }

  async setMemberFlag(id: string, ext: string, flag: 'muted' | 'deaf', on: boolean): Promise<boolean> {
    return (await this.run(FLAG, id, [ext, flag, on ? '1' : '0'])) === 1;
  }

  async setRoom(id: string, field: 'locked' | 'recording', value: string): Promise<boolean> {
    return (await this.run(ROOM_SET, id, [field, value])) === 1;
  }

  async remove(id: string): Promise<void> {
    const redis = await getRedis();
    await redis.multi().del([roomKey(id), membersKey(id)]).sRem(ROOMS_KEY, id).exec();
  }

  private async run(script: string, id: string, args: string[], withRooms = false): Promise<unknown> {
    const redis = await getRedis();
    const keys = withRooms ? [roomKey(id), membersKey(id), ROOMS_KEY] : [roomKey(id), membersKey(id)];
    return redis.eval(script, { keys, arguments: args });
  }
}
