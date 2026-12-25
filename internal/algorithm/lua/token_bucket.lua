-- Token bucket. State: tokens, time, unit. One token is `unit` parts, and
-- `gain` parts come back each microsecond. So nothing is ever rounded.
count.token_bucket = function(key, cost, gain, unit, burst)
  local full = burst * unit
  local real = clock()
  local tokens, time, old = stored(key)
  if not tokens then tokens, time, old = full, real, unit end
  if old ~= unit then -- the rate has changed: the same tokens in new parts, rounded down
    local number = math.floor(tokens / old)
    if number >= burst then
      tokens = full
    else
      tokens = number * unit + math.max(0, math.floor((tokens - number * old) / old * unit) - 1)
    end
  end

  local now = math.max(real, time) -- a clock that went back brings no tokens
  local passed = math.min(now - time, math.ceil(full / gain))
  tokens = math.min(full, math.min(full, tokens) + passed * gain)

  local need = cost * unit
  local allowed = tokens >= need
  local retry = math.ceil((need - tokens) / gain) + now - real
  return allowed, function(counts)
    if counts then
      tokens = tokens - need
      save(key, math.ceil((full - tokens) / gain) + now - real, tokens, now, unit)
    end
    local reset = tokens < full and math.ceil((full - tokens) / gain) + now - real or 0
    return answer(allowed, math.floor(tokens / unit), retry, reset, now)
  end
end

give.token_bucket = function(key, cost, at, gain, unit, burst)
  local tokens, time, old = stored(key)
  -- Gone, or the rate has changed, or a new state after the clock went back.
  if old ~= unit or time < at then return end
  local passed = math.min(math.max(clock(), time) - at, math.ceil(cost * unit / gain))
  local back = math.max(0, cost * unit - passed * gain)
  correct(key, math.min(burst * unit, tokens + back), time, unit)
end
