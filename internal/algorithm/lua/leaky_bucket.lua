-- State: level, time, unit. One request is `unit` parts, and `leak` parts run
-- out each microsecond. So nothing is ever rounded.
local leak, unit, burst = tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
local full = burst * unit
local real = clock()
local level, time, old = stored()
if not level then level, time, old = 0, real, unit end
if old ~= unit then -- the rate has changed: the same level in new parts, rounded up
  local count = math.floor(level / old)
  if count >= burst then
    level = full
  else
    level = count * unit + math.ceil((level - count * old) / old * unit) + 1
  end
end

local now = math.max(real, time) -- a clock that went back drains nothing
local passed = math.min(now - time, math.ceil(full / leak))
level = math.max(0, math.min(full, level) - passed * leak)

local need = cost * unit
local room = full - level -- level + need could pass the exact numbers
local allowed = need <= room
local retry = math.ceil((need - room) / leak) + now - real
if allowed then
  level = level + need
  save(math.ceil(level / leak) + now - real, level, now, unit)
end
local reset = level > 0 and math.ceil(level / leak) + now - real or 0
return answer(allowed, math.floor((full - level) / unit), retry, reset, now)
