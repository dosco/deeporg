-- Every key is in the same queue slot. The sorted set score is the next
-- eligible time for a waiting task, or the lease deadline for a running one.
local due, bodies, attempts, owners, terminal, dead = unpack(KEYS)
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
local op, id = ARGV[1], ARGV[2]
local retention = 604800000

local function finish(id, reason)
    if reason then
        redis.call('XADD', dead, 'MAXLEN', '~', 10000, '*',
            'id', id, 'body', redis.call('HGET', bodies, id),
            'attempt', redis.call('HGET', attempts, id), 'reason', reason)
    end
    redis.call('ZREM', due, id)
    redis.call('HDEL', owners, id)
    redis.call('ZADD', terminal, now + retention, id)
end

if op == 'enqueue' or op == 'claim' then
    for _, expired in ipairs(redis.call('ZRANGEBYSCORE', terminal, '-inf', now, 'LIMIT', 0, 32)) do
        redis.call('HDEL', bodies, expired)
        redis.call('HDEL', attempts, expired)
        redis.call('ZREM', terminal, expired)
    end
end

if op == 'register' then
    for i = 2, #ARGV, 2 do
        redis.call('HSETNX', bodies, ARGV[i], ARGV[i+1])
        redis.call('ZADD', due, 'NX', now, ARGV[i])
    end
    return 1
end

if op == 'enqueue' then
    local previous = redis.call('HGET', bodies, id)
    if previous then
        if previous ~= ARGV[3] then return redis.error_reply('task ID reused with different body') end
        -- A committed outbox row can restore its eligibility index after
        -- an interrupted write. Never shorten a current lease or retry.
        local expires = redis.call('ZSCORE', terminal, id)
        -- A surviving installation row can outlive the retry limit or a
        -- restored snapshot. Limit re-offers to one per minute per version.
        if expires and ARGV[5] == '1' and tonumber(expires) <= now + retention - 60000 then
            redis.call('ZREM', terminal, id)
            redis.call('HDEL', attempts, id)
            expires = false
        end
        if not expires then
            redis.call('ZADD', due, 'NX', now + tonumber(ARGV[4]), id)
        end
        return 0
    end
    redis.call('HSET', bodies, id, ARGV[3])
    redis.call('ZADD', due, now + tonumber(ARGV[4]), id)
    return 1
end

if op == 'claim' then
    local lease, max = tonumber(ARGV[3]), tonumber(ARGV[4])
    for _, nextID in ipairs(redis.call('ZRANGEBYSCORE', due, '-inf', now, 'LIMIT', 0, 16)) do
        local n = tonumber(redis.call('HGET', attempts, nextID) or '0')
        if n >= max and ARGV[5] ~= "1" then
            finish(nextID, 'lease expired on final attempt')
        else
            redis.call('HINCRBY', attempts, nextID, 1)
            redis.call('HSET', owners, nextID, ARGV[2])
            redis.call('ZADD', due, now + lease, nextID)
            return {nextID, redis.call('HGET', bodies, nextID), n + 1}
        end
    end
    return {}
end

local deadline = redis.call('ZSCORE', due, id)
if not deadline or tonumber(deadline) <= now or redis.call('HGET', owners, id) ~= ARGV[3] then
    return 0
end
if op == 'renew' then
    redis.call('ZADD', due, now + tonumber(ARGV[4]), id)
elseif op == 'done' then
    finish(id, nil)
elseif op == 'dead' then
    finish(id, ARGV[4])
elseif op == 'repeat' or op == 'retry' then
    if op == 'repeat' then redis.call('HDEL', attempts, id) end
    redis.call('ZADD', due, now + tonumber(ARGV[4]), id)
    redis.call('HDEL', owners, id)
else
    return redis.error_reply('unknown task transition')
end
return 1
