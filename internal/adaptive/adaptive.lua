-- How much of a limit may be used, from signals of the service behind it.
--
-- KEYS: a hash with v, the share in millionths; s, the smoothed signal; c, when
-- the share changed; h, when a signal came last.
-- ARGV: default and floor in millionths, pause and stale in microseconds, and
-- to report a signal: the signal and its target.
--
-- Returns {share, 1 if signals are fresh}.
local key = KEYS[1]
local default, floor = tonumber(ARGV[1]), tonumber(ARGV[2])
local pause, stale = tonumber(ARGV[3]), tonumber(ARGV[4])
local t = redis.call('TIME')
local now = t[1] * 1000000 + t[2]
local old = redis.call('HMGET', key, 'v', 's', 'c', 'h')
local share, smooth, changed, heard = tonumber(old[1]), tonumber(old[2]), tonumber(old[3]), tonumber(old[4])

-- A clock that was set back makes old signals look new. They are not.
local fresh = heard and now - heard < stale and heard <= now
if not ARGV[5] then
  if fresh then return {math.max(floor, share), 1} end
  return {default, 0}
end

local signal, target = tonumber(ARGV[5]), tonumber(ARGV[6])
if not fresh then
  share, smooth, changed = default, nil, now
end
share = math.max(floor, share) -- the policy may have changed
smooth = smooth and smooth + 0.3 * (signal - smooth) or signal
if now - changed >= pause then
  local want = share
  if smooth > 1.1 * target then
    want = math.max(floor, math.floor(share * 0.8))
  elseif smooth < 0.9 * target then
    want = math.min(1000000, share + 50000)
  end
  if want ~= share then
    share, changed = want, now
    smooth = nil -- it was measured under the old limit
  end
end
if smooth then
  redis.call('HSET', key, 's', string.format('%.17g', smooth))
else
  redis.call('HDEL', key, 's')
end
redis.call('HSET', key, 'v', share, 'c', string.format('%.0f', changed), 'h', string.format('%.0f', now))
redis.call('PEXPIRE', key, math.ceil(stale / 1000) + 1000)
return {share, 1}
