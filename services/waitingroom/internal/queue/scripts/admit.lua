-- Let the next buyers in, at no more than the configured rate.
-- Every copy of the service runs this every second. Because the allowance lives in Redis and the
-- script is atomic, ten copies admit exactly as many as one would: no leader needed.
--
-- KEYS: 1 cfg   2 line   3 seen   4 admitted   5 bucket
-- ARGV: 1 idle limit (ms)  2 burst (seconds of allowance)  3 most places to look at  4 now (ms, tests only)
-- Returns {admitted, skipped as absent}, or {-1, 0} if there is no queue.

local cfg, line, seen, admitted, bucket = KEYS[1], KEYS[2], KEYS[3], KEYS[4], KEYS[5]

local now = tonumber(ARGV[4])
if not now then
  local t = redis.call('TIME')
  now = t[1] * 1000 + math.floor(t[2] / 1000)
end

local c = redis.call('HMGET', cfg, 'sale_at', 'per_minute', 'window_ms', 'expires_at')
local sale, per_minute, window, expires = tonumber(c[1]), tonumber(c[2]), tonumber(c[3]), c[4]
if not sale then
  return {-1, 0}
end

redis.call('ZREMRANGEBYSCORE', admitted, '-inf', now) -- forget finished admissions
if now < sale then
  return {0, 0}
end

-- A token bucket. Allowance grows with time; the cap stops a quiet hour from being saved up
-- and spent on a stampede.
local b = redis.call('HMGET', bucket, 'tokens', 'at')
local tokens, at = tonumber(b[1]) or 0, tonumber(b[2]) or sale
local cap = math.max(1, per_minute * tonumber(ARGV[2]) / 60)
tokens = math.min(cap, tokens + math.max(0, now - at) * per_minute / 60000)

local count, skipped, looked = 0, 0, 0
while tokens >= 1 and looked < tonumber(ARGV[3]) do -- the limit keeps the script short: it blocks Redis
  local head = redis.call('ZPOPMIN', line)
  if #head == 0 then
    break
  end
  local user = head[1]
  looked = looked + 1

  local last = tonumber(redis.call('ZSCORE', seen, user))
  redis.call('ZREM', seen, user)
  -- Gone when their turn came: the place is dropped and costs no allowance.
  if last and now - last <= tonumber(ARGV[1]) then
    redis.call('ZADD', admitted, now + window, user)
    tokens = tokens - 1
    count = count + 1
  else
    skipped = skipped + 1
  end
end

redis.call('HSET', bucket, 'tokens', tostring(tokens), 'at', now)
redis.call('PEXPIREAT', bucket, expires)
redis.call('PEXPIREAT', admitted, expires)
return {count, skipped}
