-- State: the theoretical arrival time.
local interval, tolerance = tonumber(ARGV[2]), tonumber(ARGV[3])
local now = clock()
local tat = math.max(stored() or 0, now)
local new = tat + interval * cost

local allowed = new - now <= tolerance
if allowed then
  tat = new
  save(tat - now, tat)
end
return answer(allowed, math.floor((tolerance - (tat - now)) / interval), new - tolerance - now, tat - now, now)
