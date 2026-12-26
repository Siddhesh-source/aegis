-- Who may use how much of one limit in a round, by weight and recent demand.
--
-- KEYS: a hash, and for a request with an ID: what remembers it.
-- Fields: "#" holds the round and the pool, which is what nobody has asked for.
-- Each member has its weight, reserve, share, what it used of that, what it
-- asked for in this round, the cost that was refused last, for how many
-- rounds it has been quiet, and which part of the round was over when it asked
-- first.
--
-- ARGV: take or back, member, cost, weight, reserve, all reserves together,
-- capacity of a round, length of a round in microseconds. Reserves are parts
-- of the capacity.
--
-- take returns {allowed, what is left for the member, microseconds until the
-- next round}. back returns {1}.
local key, memo = KEYS[1], KEYS[2]
local what, member, cost = ARGV[1], ARGV[2], tonumber(ARGV[3])
local W, R, SHARE, USED, ASKED, REFUSED, QUIET, LATE = 1, 2, 3, 4, 5, 6, 7, 8
local most = 1000 -- members; further ones share one place

local function read(v)
  local n = {}
  for x in string.gmatch(v, '%S+') do n[#n + 1] = tonumber(x) end
  return n
end
local function write(name, m)
  for i = 1, #m do m[i] = string.format('%.6f', m[i]) end
  redis.call('HSET', key, name, table.concat(m, ' '))
end

if what == 'back' then
  for _, name in ipairs({member, '*'}) do
    local v = redis.call('HGET', key, name)
    if v then
      local m = read(v)
      m[USED] = math.max(0, m[USED] - cost)
      write(name, m)
      break
    end
  end
  if memo then redis.call('DEL', memo) end
  return {1}
end

local weight, reserve, reserved = tonumber(ARGV[4]), tonumber(ARGV[5]), tonumber(ARGV[6])
local capacity, length = tonumber(ARGV[7]), tonumber(ARGV[8])
local t = redis.call('TIME')
local now = t[1] * 1000000 + t[2]
local round = math.floor(now / length)
local wait = (round + 1) * length - now
local free = capacity * (1 - reserved)

local state = redis.call('HGET', key, '#')
state = state and read(state) or {round, free}
local passed = round - state[1]
if passed > 0 then -- a clock that was set back starts no round
  local members, total = {}, 0
  local all = redis.call('HGETALL', key)
  for i = 1, #all, 2 do
    if all[i] ~= '#' then
      local m = read(all[i + 1])
      -- Who came late in the round would have asked for more in a whole one.
      local last = passed == 1 and m[ASKED] / math.max(0.1, 1 - m[LATE]) or 0
      m[QUIET] = last > 0 and 0 or m[QUIET] + passed
      if m[QUIET] > 30 then
        redis.call('HDEL', key, all[i])
      else
        -- A small share is saved until it pays for what was refused.
        m.saved = math.min(math.max(0, m[SHARE] - m[USED]), m[REFUSED])
        -- One request is kept for those who ask seldom, so that a flood does not
        -- shut them out.
        m.want = math.max(0, math.max(last, m[REFUSED], 1) - m[R] * capacity)
        m.name, total = all[i], total + m[W]
        members[#members + 1] = m
      end
    end
  end
  -- Those who want little for their weight get all of it. The others divide
  -- what is left.
  table.sort(members, function(a, b) return a.want / a[W] < b.want / b[W] end)
  for _, m in ipairs(members) do
    local part = math.min(m.want, free * m[W] / total)
    free, total = free - part, total - m[W]
    m[SHARE], m[USED], m[ASKED] = m[R] * capacity + part + m.saved, 0, 0
    write(m.name, m)
  end
  state = {round, math.max(0, free)}
end

local v = redis.call('HGET', key, member)
if not v and redis.call('HLEN', key) > most then
  member, weight, reserve = '*', 1, 0
  v = redis.call('HGET', key, member)
end
local m = v and read(v) or {weight, reserve, reserve * capacity, 0, 0, 0, 0, 0}
m[W], m[R] = weight, reserve
local ok = 1
if not (memo and redis.call('EXISTS', memo) == 1) then
  if m[ASKED] == 0 then m[LATE] = 1 - wait / length end
  m[ASKED] = m[ASKED] + cost
  local own = math.min(cost, math.max(0, m[SHARE] - m[USED]))
  if cost - own <= state[2] + 1e-6 then
    m[USED], state[2], m[REFUSED] = m[USED] + own, math.max(0, state[2] - (cost - own)), 0
    if memo then redis.call('SET', memo, 1, 'PX', 60000) end
  else
    m[REFUSED], ok = cost, 0
  end
end
local left = math.floor(math.max(0, m[SHARE] - m[USED]) + state[2])
write(member, m)
write('#', state)
redis.call('PEXPIRE', key, math.ceil(32 * length / 1000))
return {ok, left, wait}
