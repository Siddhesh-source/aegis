-- Leaky bucket. State: level, time, unit. One request is `unit` parts, and
-- `leak` parts run out each microsecond. So nothing is ever rounded.
count.leaky_bucket = function(key, cost, leak, unit, burst)
  local full = burst * unit
  local real = clock()
  local level, time, old = stored(key)
  if not level then level, time, old = 0, real, unit end
  if old ~= unit then -- the rate has changed: the same level in new parts, rounded up
    local number = math.floor(level / old)
    if number >= burst then
      level = full
    else
      level = number * unit + math.ceil((level - number * old) / old * unit) + 1
    end
  end

  local now = math.max(real, time) -- a clock that went back drains nothing
  local passed = math.min(now - time, math.ceil(full / leak))
  level = math.max(0, math.min(full, level) - passed * leak)

  local need = cost * unit
  local room = full - level -- level + need could pass the exact numbers
  local allowed = need <= room
  local retry = math.ceil((need - room) / leak) + now - real
  return allowed, function(counts)
    if counts then
      level = level + need
      save(key, math.ceil(level / leak) + now - real, level, now, unit)
    end
    local reset = level > 0 and math.ceil(level / leak) + now - real or 0
    return answer(allowed, math.floor((full - level) / unit), retry, reset, now)
  end
end

give.leaky_bucket = function(key, cost, at, leak, unit)
  local level, time, old = stored(key)
  -- Gone, or the rate has changed, or a new state after the clock went back.
  if old ~= unit or time < at then return end
  local passed = math.min(math.max(clock(), time) - at, math.ceil(cost * unit / leak))
  local back = math.max(0, cost * unit - passed * leak)
  correct(key, math.max(0, level - back), time, unit)
end
