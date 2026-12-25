-- State: tokens, time, unit. One token is `unit` parts, and `gain` parts come
-- back each microsecond. So nothing is ever rounded.
local gain, unit, burst = tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
local full = burst * unit
local real = clock()
local tokens, time, old = stored()
if not tokens then tokens, time, old = full, real, unit end
if old ~= unit then -- the rate has changed: the same tokens in new parts, rounded down
  local count = math.floor(tokens / old)
  if count >= burst then
    tokens = full
  else
    tokens = count * unit + math.max(0, math.floor((tokens - count * old) / old * unit) - 1)
  end
end

local now = math.max(real, time) -- a clock that went back brings no tokens
local passed = math.min(now - time, math.ceil(full / gain))
tokens = math.min(full, math.min(full, tokens) + passed * gain)

local need = cost * unit
local allowed = tokens >= need
local retry = math.ceil((need - tokens) / gain) + now - real
if allowed then
  tokens = tokens - need
  save(math.ceil((full - tokens) / gain) + now - real, tokens, now, unit)
end
local reset = tokens < full and math.ceil((full - tokens) / gain) + now - real or 0
return answer(allowed, math.floor(tokens / unit), retry, reset, now)
