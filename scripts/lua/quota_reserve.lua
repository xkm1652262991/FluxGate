-- quota_reserve.lua
-- KEYS[1]: fg:q:{t:<tid>}:acct
-- KEYS[2]: fg:q:{t:<tid>}:key:<kid>
-- KEYS[3]: fg:q:{t:<tid>}:resv:<req_id>
-- KEYS[4]: fg:q:{t:<tid>}:inflight
--
-- ARGV[1]: req_id
-- ARGV[2]: kid
-- ARGV[3]: reserve_amt
-- ARGV[4]: now_ms
-- ARGV[5]: lease_ms

local function to_num(v, def)
    if v == false or v == nil then
        return def
    end
    local n = tonumber(v)
    if n == nil then
        return def
    end
    return n
end

local req_id = tostring(ARGV[1])
local kid = to_num(ARGV[2], 0)
local reserve_amt = to_num(ARGV[3], 0)
if reserve_amt < 0 then reserve_amt = 0 end
local now_ms = to_num(ARGV[4], 0)
local lease_ms = to_num(ARGV[5], 300000)

if redis.call('EXISTS', KEYS[1]) == 0 then
    return {-1, 'ACCT_CACHE_MISS', 0}
end

if kid > 0 and redis.call('EXISTS', KEYS[2]) == 0 then
    return {-2, 'KEY_CACHE_MISS', 0}
end

if redis.call('EXISTS', KEYS[3]) == 1 then
    local existing_state = redis.call('HGET', KEYS[3], 'state')
    if existing_state == 'RESERVED' then
        local existing_resv = to_num(redis.call('HGET', KEYS[3], 'reserved'), 0)
        return {1, 'ALREADY_RESERVED', existing_resv}
    end
    return {0, 'TERMINAL_REQUEST_ID', 0}
end

local acct_avail = to_num(redis.call('HGET', KEYS[1], 'avail'), 0)
if acct_avail < reserve_amt then
    return {0, 'TENANT_INSUFFICIENT_QUOTA', acct_avail}
end

local unlimited = 1
if kid > 0 then
    unlimited = to_num(redis.call('HGET', KEYS[2], 'unlimited'), 1)
    if unlimited == 0 then
        local key_avail = to_num(redis.call('HGET', KEYS[2], 'avail'), 0)
        if key_avail < reserve_amt then
            return {0, 'KEY_INSUFFICIENT_QUOTA', key_avail}
        end
    end
end

redis.call('HINCRBY', KEYS[1], 'avail', -reserve_amt)
redis.call('HINCRBY', KEYS[1], 'frozen', reserve_amt)

if kid > 0 and unlimited == 0 then
    redis.call('HINCRBY', KEYS[2], 'avail', -reserve_amt)
    redis.call('HINCRBY', KEYS[2], 'frozen', reserve_amt)
end

redis.call('HSET', KEYS[3],
    'kid', tostring(kid),
    'reserved', tostring(reserve_amt),
    'actual', '0',
    'state', 'RESERVED',
    'ts_ms', tostring(now_ms)
)
redis.call('EXPIRE', KEYS[3], 86400)
redis.call('ZADD', KEYS[4], now_ms + lease_ms, req_id)

return {1, 'RESERVED', reserve_amt}
