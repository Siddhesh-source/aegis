-- State: a sorted set with one entry for each admitted request, by time. An
-- entry is "<sum of all costs up to it>:<its cost>". So what the window holds
-- is the difference of two entries, and nothing has to be added up.
local limit, length = tonumber(ARGV[2]), tonumber(ARGV[3])

local function entry(rank)
  local e = redis.call('ZRANGE', key, rank, rank, 'WITHSCORES')
  if not e[1] then return end
  local sum, own = string.match(e[1], '(%d+):(%d+)')
  return tonumber(sum), tonumber(own), tonumber(e[2])
end

local real = clock()
local sum, _, newest = entry(-1)
sum, newest = sum or 0, newest or 0
local now = math.max(real, newest) -- a clock that went back lets nothing expire
local size = redis.call('ZCARD', key)
local first = redis.call('ZCOUNT', key, '-inf', whole(now - length)) -- entries that are over
local base = sum -- the sum before the window
if first < size then
  local s, own = entry(first)
  base = s - own
end
local used = sum - base

local allowed = used + cost <= limit
local retry = 0
if allowed then
  if used == 0 then
    redis.call('UNLINK', key)
    sum, first = 0, 0
  end
  sum, used, newest = sum + cost, used + cost, now
  -- Entries of the same time are sorted as text, so the sum has a fixed width.
  redis.call('ZADD', key, whole(now), string.format('%016.0f:%.0f', sum, cost))
  if first > 0 then
    redis.call('ZREMRANGEBYRANK', key, 0, math.min(first, 100) - 1) -- a bounded step
  end
  redis.call('PEXPIRE', key, whole(keep(now + length - real)))
else -- the first entry whose end makes enough room
  local enough = base + used + cost - limit
  local low, high = first, size - 1
  while low < high do
    local middle = math.floor((low + high) / 2)
    if entry(middle) >= enough then high = middle else low = middle + 1 end
  end
  local _, _, at = entry(low)
  retry = at + length - real
end
return answer(allowed, limit - used, retry, used > 0 and newest + length - real or 0, now)
