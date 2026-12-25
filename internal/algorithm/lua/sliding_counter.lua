-- State: number of the newest slot, then the counts of it and of older ones.
-- A slot counts in full until its last microsecond has left the window. So no
-- timing of requests gets more than the limit into any window.
local limit, length, slot = tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
local function over(number) return (number + 1) * slot - 1 + length end

local real = clock()
local old = {stored()}
local newest = table.remove(old, 1) or 0
local now = math.max(real, newest * slot) -- a clock that went back stays in the later slot
local current = math.floor(now / slot)

local counts, first, last, used = {}, nil, 1, 0 -- counts[1] is the current slot
for i, count in ipairs(old) do
  local number = newest - i + 1
  if count > 0 and over(number) > now then
    last = current - number + 1
    first = first or last
    counts[last] = count
    used = used + count
  end
end

local allowed = used + cost <= limit
local retry = 0
if allowed then
  counts[1] = (counts[1] or 0) + cost
  used, first = used + cost, 1
  for i = 1, last do counts[i] = counts[i] or 0 end
  save(over(current) - real, current, unpack(counts, 1, last))
else -- when enough of the oldest slots are over
  local left = used
  for i = last, 1, -1 do
    left = left - (counts[i] or 0)
    if left + cost <= limit then
      retry = over(current - i + 1) - real
      break
    end
  end
end
return answer(allowed, limit - used, retry, used > 0 and over(current - first + 1) - real or 0, now)
