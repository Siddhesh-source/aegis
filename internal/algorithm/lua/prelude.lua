-- Shared by all scripts. State is a few whole numbers in one string.
local key, cost = KEYS[1], tonumber(ARGV[1])

-- Microseconds, on the clock of Redis. It stands still while a script runs.
local function clock()
  local t = redis.call('TIME')
  return t[1] * 1000000 + t[2]
end

-- How many milliseconds to keep a state that equals no state after us.
local function keep(us)
  return math.ceil(us / 1000) + 1000
end

local function whole(n) return string.format('%.0f', n) end

local function stored()
  local numbers = {}
  for n in string.gmatch(redis.call('GET', key) or '', '%d+') do
    numbers[#numbers + 1] = tonumber(n)
  end
  return unpack(numbers)
end

local function save(us, ...)
  local numbers = {...}
  for i, n in ipairs(numbers) do numbers[i] = whole(n) end
  redis.call('SET', key, table.concat(numbers, ' '), 'PX', whole(keep(us)))
end

local function answer(allowed, remaining, retry, reset, at)
  return {allowed and 1 or 0, math.max(0, remaining), allowed and 0 or retry, reset, at}
end
