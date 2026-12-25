-- Takes back one decision, at most once.
--
-- KEYS: as for the decision, with its record. ARGV: what it asked for, cost,
-- and for each limit its algorithm, when it was counted, the number of its
-- arguments, and those. Returns 1 if this call gave something back.
local asks, cost = ARGV[1], tonumber(ARGV[2])
local record = KEYS[#KEYS]
local before, status, rest = string.match(redis.call('GET', record) or '', '^(%S+) (%d) (.*)$')
-- Without a record, nobody knows whether it was given back already.
if before ~= asks or status ~= '1' or string.sub(rest, 1, 1) ~= '1' then return 0 end

local position = 3
for i = 1, #KEYS - 1 do
  local name, at, size = ARGV[position], tonumber(ARGV[position + 1]), tonumber(ARGV[position + 2])
  local args = {}
  for j = 1, size do args[j] = tonumber(ARGV[position + 2 + j]) end
  position = position + 3 + size
  give[name](KEYS[i], cost, at, unpack(args))
end
redis.call('SET', record, asks .. ' 2 ' .. rest, 'KEEPTTL')
return 1
