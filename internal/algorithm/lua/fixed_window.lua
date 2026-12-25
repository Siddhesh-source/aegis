-- State: start of the window, count.
local limit, length, offset = tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
local real = clock()
local from, count = stored()
local now = math.max(real, from or 0) -- a clock that went back stays in the later window

local start, finish
if length > 0 then
  start = now - (now - offset) % length
  finish = start + length
else -- days and months differ in length, so the caller sends their edges
  for i = 5, #ARGV - 1 do
    local a, b = tonumber(ARGV[i]), tonumber(ARGV[i + 1])
    if a <= now and now < b then start, finish = a, b end
  end
  if not start then return {-1, now} end
end
if from ~= start then count = 0 end

local allowed = count + cost <= limit
if allowed then
  count = count + cost
  save(finish - real, start, count)
end
return answer(allowed, limit - count, finish - real, count > 0 and finish - real or 0, now)
