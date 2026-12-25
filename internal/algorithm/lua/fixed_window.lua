-- Fixed window. State: start of the window, what it holds.
local function window(at, length, offset, ...)
  if length > 0 then
    local start = at - (at - offset) % length
    return start, start + length
  end
  -- Days and months differ in length, so the caller sends their edges.
  local edges = {...}
  for i = 1, #edges - 1 do
    if edges[i] <= at and at < edges[i + 1] then return edges[i], edges[i + 1] end
  end
end

count.fixed_window = function(key, cost, limit, length, offset, ...)
  local real = clock()
  local from, held = stored(key)
  local now = math.max(real, from or 0) -- a clock that went back stays in the later window
  local start, finish = window(now, length, offset, ...)
  if not start then return nil, now end
  if from ~= start then held = 0 end

  local allowed = held + cost <= limit
  return allowed, function(counts)
    if counts then
      held = held + cost
      save(key, finish - real, start, held)
    end
    return answer(allowed, limit - held, finish - real, held > 0 and finish - real or 0, now)
  end
end

give.fixed_window = function(key, cost, at, _, ...)
  local from, held = stored(key)
  if from and from == window(at, ...) then -- still the window it was counted in
    correct(key, from, math.max(0, held - cost))
  end
end
