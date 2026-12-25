-- GCRA. State: the theoretical arrival time.
count.gcra = function(key, cost, interval, tolerance)
  local now = clock()
  local tat = math.max(stored(key) or 0, now)
  local new = tat + interval * cost
  local allowed = new - now <= tolerance
  return allowed, function(counts)
    if counts then
      tat = new
      save(key, tat - now, tat)
    end
    return answer(allowed, math.floor((tolerance - (tat - now)) / interval), new - tolerance - now, tat - now, now)
  end
end

give.gcra = function(key, cost, at, interval)
  local tat = stored(key)
  local passed = clock() - at
  if tat and passed >= 0 then -- before `at`, nobody knows how much time has returned
    correct(key, tat - math.max(0, interval * cost - passed))
  end
end
