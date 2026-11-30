-- Where does this buyer stand? With join=1, give them a place first if they have none.
-- One script, so reading the clock, deciding and writing happen as ONE step: Redis runs
-- nothing else in between.
--
-- KEYS: 1 cfg   2 line   3 seen   4 admitted   5 seq
-- ARGV: 1 user  2 join (0|1)  3 random number in [0,1)  4 lobby lead (ms)  5 now (ms, tests only)
-- Returns {state, number}.

local cfg, line, seen, admitted, seq = KEYS[1], KEYS[2], KEYS[3], KEYS[4], KEYS[5]
local user, join = ARGV[1], ARGV[2] == '1'

local now = tonumber(ARGV[5])
if not now then
  local t = redis.call('TIME') -- ONE clock for every copy of the service
  now = t[1] * 1000 + math.floor(t[2] / 1000)
end

local sale = tonumber(redis.call('HGET', cfg, 'sale_at'))
if not sale then
  return {'no_queue', 0}
end

local until_ms = tonumber(redis.call('ZSCORE', admitted, user))
if until_ms then
  if until_ms > now then
    return {'admitted', until_ms} -- a refresh or a second device changes nothing
  end
  redis.call('ZREM', admitted, user) -- their time ran out
end

local opens = sale - tonumber(ARGV[4])
if now < opens then
  return {'not_open', opens}
end

if redis.call('ZSCORE', line, user) == false then
  if not join then
    return {'none', 0}
  end
  local score
  if now < sale then
    -- The waiting room: a random score IS the random order. Joining early buys nothing.
    score = ARGV[3]
  else
    -- After the start: behind everyone from the waiting room (scores below 1), first come first served.
    score = 1 + redis.call('INCR', seq)
  end
  redis.call('ZADD', line, 'NX', score, user) -- NX: one place per buyer, never re-rolled
end

redis.call('ZADD', seen, now, user)

local expires = redis.call('HGET', cfg, 'expires_at')
for _, key in ipairs({line, seen, seq}) do
  redis.call('PEXPIREAT', key, expires)
end

if now < sale then
  return {'lobby', sale} -- no position yet: nobody has one until the sale starts
end
return {'queued', redis.call('ZRANK', line, user) + 1}
