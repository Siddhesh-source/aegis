-- The budgets that one region holds for one limit.
--
-- KEYS: a hash. Each grant is a field: its number, with what is left of it,
-- when it ends, when the whole limit is as if unused, and when the coordinator
-- counted it. An x before the number means that it only waits to be returned.
-- "ask" and "rate" are not grants. All times but the last are
-- those of this Redis.
--
-- spend cost ahead      {enough, now, left, reset, grant that paid, ask, rate,
--                       and for each grant that is over: number, left, counted}
-- put number left asked last reset counted    1 if it can be spent
-- keep number left asked last reset counted   1; it waits so long to be returned
-- refund number cost                          1 if the grant is not over
local key, what = KEYS[1], ARGV[1]
local t = redis.call('TIME')
local now = t[1] * 1000000 + t[2]
local function text(n) return string.format('%.0f', n) end
local function read(v)
  local n = {}
  for x in string.gmatch(v, '%d+') do n[#n + 1] = tonumber(x) end
  return n
end
local function write(number, g)
  redis.call('HSET', key, number, text(g[1]) .. ' ' .. text(g[2]) .. ' ' .. text(g[3]) .. ' ' .. text(g[4]))
end
local function live() redis.call('PEXPIRE', key, 120000) end -- longer than the coordinator remembers a grant

if what == 'put' or what == 'keep' then
  local number = ARGV[2]
  local g = {tonumber(ARGV[3]), ARGV[4] + ARGV[5], ARGV[4] + ARGV[6], tonumber(ARGV[7])}
  if what == 'keep' then
    number, g[2] = 'x' .. number, now + ARGV[5]
  elseif g[2] <= now then
    return 0
  end
  if redis.call('HEXISTS', key, number) == 1 then return 1 end -- sent twice
  write(number, g)
  live()
  return 1
end
if what == 'refund' then
  local v = redis.call('HGET', key, ARGV[2])
  local g = v and read(v)
  if not g or g[2] <= now then return 0 end
  g[1] = g[1] + ARGV[3]
  write(ARGV[2], g)
  return 1
end

local cost, ahead = tonumber(ARGV[2]), tonumber(ARGV[3])
local all = redis.call('HGETALL', key)
local grants, over, left, reset, asked = {}, {}, 0, 0, 0
local rate = {0, 0, 0} -- a second, what was asked for in it, and in the one before
for i = 1, #all, 2 do
  local name, n = all[i], read(all[i + 1])
  if name == 'ask' then
    asked = n[1]
  elseif name == 'rate' then
    rate = n
  elseif n[2] <= now then
    redis.call('HDEL', key, name)
    if n[1] > 0 then
      local number = string.gsub(name, 'x', '')
      over[#over + 1], over[#over + 2], over[#over + 3] = number, text(n[1]), text(n[4])
    end
  elseif string.sub(name, 1, 1) ~= 'x' then
    grants[#grants + 1] = {name, n}
    left, reset = left + n[1], math.max(reset, n[3] - now)
  end
end

local second = tonumber(t[1])
if rate[1] ~= second then rate = {second, 0, rate[1] == second - 1 and rate[2] or 0} end
rate[2] = rate[2] + cost
local a_second = math.max(rate[2], rate[3])

local paid = '0'
local enough = left >= cost
if enough then
  table.sort(grants, function(a, b) return a[2][2] < b[2][2] end) -- what ends first goes first
  local need, lasts = cost, 0
  for _, g in ipairs(grants) do
    local part = math.min(need, g[2][1])
    if part > 0 then
      g[2][1], need = g[2][1] - part, need - part
      write(g[1], g[2])
      if paid == '0' then paid = g[1] end
    end
    if g[2][2] > now + ahead then lasts = lasts + g[2][1] end
  end
  left = left - cost
  -- One node of the region asks for more before this runs out or ends.
  if cost > 0 and asked <= now and lasts < a_second * ahead / 1000000 then
    asked = now + ahead
    redis.call('HSET', key, 'ask', text(asked))
  else
    asked = 0
  end
else
  asked = 0
end
if cost > 0 and #all > 0 then
  redis.call('HSET', key, 'rate', text(rate[1]) .. ' ' .. text(rate[2]) .. ' ' .. text(rate[3]))
  live()
end
local reply = {enough and '1' or '0', text(now), text(left), text(reset), paid, asked > 0 and '1' or '0', text(a_second)}
for _, v in ipairs(over) do reply[#reply + 1] = v end
return reply
