-- Sliding window log. State: a sorted set with one entry for each admitted
-- request, by time. An entry is "<sum of all costs up to it>:<its cost>". So
-- what the window holds is the difference of two entries, and nothing has to
-- be added up.
local function entry(key, rank)
  local e = redis.call('ZRANGE', key, rank, rank, 'WITHSCORES')
  if not e[1] then return end
  local sum, own = string.match(e[1], '(%d+):(%d+)')
  return tonumber(sum), tonumber(own), tonumber(e[2])
end

-- Entries of the same time are sorted as text, so the sum has a fixed width.
local function member(sum, own) return string.format('%016.0f:%.0f', sum, own) end

count.sliding_window_log = function(key, cost, limit, length)
  local real = clock()
  local sum, _, newest = entry(key, -1)
  sum, newest = sum or 0, newest or 0
  local now = math.max(real, newest) -- a clock that went back lets nothing expire
  local size = redis.call('ZCARD', key)
  local first = redis.call('ZCOUNT', key, '-inf', whole(now - length)) -- entries that are over
  local base = sum -- the sum before the window
  if first < size then
    local s, own = entry(key, first)
    base = s - own
  end
  local used = sum - base

  local allowed = used + cost <= limit
  local retry = 0
  if not allowed then -- the first entry whose end makes enough room
    local enough = base + used + cost - limit
    local low, high = first, size - 1
    while low < high do
      local middle = math.floor((low + high) / 2)
      if entry(key, middle) >= enough then high = middle else low = middle + 1 end
    end
    local _, _, at = entry(key, low)
    retry = at + length - real
  end
  return allowed, function(counts)
    if counts then
      if used == 0 then
        redis.call('UNLINK', key)
        sum, first = 0, 0
      end
      used, newest = used + cost, now
      redis.call('ZADD', key, whole(now), member(sum + cost, cost))
      if first > 0 then
        redis.call('ZREMRANGEBYRANK', key, 0, math.min(first, 100) - 1) -- a bounded step
      end
      redis.call('PEXPIRE', key, whole(keep(key, now + length - real)))
    end
    return answer(allowed, limit - used, retry, used > 0 and newest + length - real or 0, now)
  end
end

give.sliding_window_log = function(key, cost, at)
  -- Entries of the same time and cost are alike, so any of them will do.
  local first = redis.call('ZCOUNT', key, '-inf', '(' .. whole(at))
  local later = redis.call('ZRANGE', key, first, first + 100, 'WITHSCORES')
  if #later > 200 then return end -- too many sums to correct in one step: the quota is lost
  local found
  for i = 1, #later, 2 do
    local sum, own = string.match(later[i], '(%d+):(%d+)')
    sum, own = tonumber(sum), tonumber(own)
    if found then
      redis.call('ZREM', key, later[i])
      redis.call('ZADD', key, later[i + 1], member(sum - cost, own))
    elseif own == cost and tonumber(later[i + 1]) == at then
      found = true
      redis.call('ZREM', key, later[i])
      -- The latest time must stay known, in case the clock goes back. Another
      -- entry of the same time does that already, and would be sorted wrongly.
      if #later == 2 then
        redis.call('ZADD', key, later[i + 1], member(sum - cost, 0))
      end
    end
  end
end
