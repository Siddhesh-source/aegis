-- Sliding window counter. State: the latest time, then what its slot holds,
-- and older slots. A slot counts in full until its last microsecond has left
-- the window. So no timing of requests gets more than the limit into any
-- window.
count.sliding_window_counter = function(key, cost, limit, length, slot)
  local function over(number) return (number + 1) * slot - 1 + length end

  local real = clock()
  local old = {stored(key)}
  local time = table.remove(old, 1) or 0
  -- A clock that went back stays at the latest moment, not only in its slot:
  -- slots that were over then are no longer stored.
  local now = math.max(real, time)
  local newest, current = math.floor(time / slot), math.floor(now / slot)

  local held, first, last, used = {}, nil, 1, 0 -- held[1] is the current slot
  for i, n in ipairs(old) do
    local number = newest - i + 1
    if n > 0 and over(number) > now then
      last = current - number + 1
      first = first or last
      held[last] = n
      used = used + n
    end
  end

  local allowed = used + cost <= limit
  local retry = 0
  if not allowed then -- when enough of the oldest slots are over
    local left = used
    for i = last, 1, -1 do
      left = left - (held[i] or 0)
      if left + cost <= limit then
        retry = over(current - i + 1) - real
        break
      end
    end
  end
  return allowed, function(counts)
    if counts then
      held[1] = (held[1] or 0) + cost
      used, first = used + cost, 1
      for i = 1, last do held[i] = held[i] or 0 end
      save(key, over(current) - real, now, unpack(held, 1, last))
    end
    return answer(allowed, limit - used, retry, used > 0 and over(current - first + 1) - real or 0, now)
  end
end

give.sliding_window_counter = function(key, cost, at, _, _, slot)
  local old = {stored(key)}
  if #old == 0 or old[1] < at then return end -- gone, or a new state after the clock went back
  local i = math.floor(old[1] / slot) - math.floor(at / slot) + 2 -- old[1] is the time
  if i >= 2 and old[i] then
    old[i] = math.max(0, old[i] - cost)
    correct(key, unpack(old))
  end
end
