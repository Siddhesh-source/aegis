-- One script is this file, the six algorithms, and decide.lua or return.lua.
--
-- count[name](key, cost, ...) judges and changes nothing. It returns whether
-- the request fits, and a function that answers, and counts first if it is
-- told to. So several limits can be judged before any of them counts.
--
-- give[name](key, cost, at, ...) takes back what was counted at that time. It
-- returns only what time has not returned already.
local count, give = {}, {}

-- Microseconds, on the clock of Redis. It stands still while a script runs.
local function clock()
  local t = redis.call('TIME')
  return t[1] * 1000000 + t[2]
end

-- How many milliseconds to keep a state that equals no state after us.
local function keep(key, us)
  return math.ceil(us / 1000) + 1000
end

local function whole(n) return string.format('%.0f', n) end

-- Most state is a few whole numbers in one string.
local function stored(key)
  local numbers = {}
  for n in string.gmatch(redis.call('GET', key) or '', '%d+') do
    numbers[#numbers + 1] = tonumber(n)
  end
  return unpack(numbers)
end

local function text(...)
  local numbers = {...}
  for i, n in ipairs(numbers) do numbers[i] = whole(n) end
  return table.concat(numbers, ' ')
end

local function save(key, us, ...)
  redis.call('SET', key, text(...), 'PX', whole(keep(key, us)))
end

-- Less is counted now, so the time to live is still long enough.
local function correct(key, ...)
  redis.call('SET', key, text(...), 'KEEPTTL')
end

local function answer(allowed, remaining, retry, reset, at)
  return {allowed and 1 or 0, math.max(0, remaining), allowed and 0 or retry, reset, at}
end
