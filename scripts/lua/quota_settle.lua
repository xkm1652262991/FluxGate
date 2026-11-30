-- quota_settle.lua
-- KEYS[1]: fg:q:{t:<tid>}:acct
-- KEYS[2]: fg:q:{t:<tid>}:key:<kid>
-- KEYS[3]: fg:q:{t:<tid>}:resv:<req_id>
-- KEYS[4]: fg:q:{t:<tid>}:inflight
--
-- ARGV[1]: req_id
-- ARGV[2]: actual_cost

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
local actual_cost = to_num(ARGV[2], 0)
if actual_cost < 0 then actual_cost = 0 end

local state = redis.call('HGET', KEYS[3], 'state')
if state == false or state == nil then
    redis.call('ZREM', KEYS[4], req_id)
    return {0, 'NOT_FOUND', 0}
end

if state == 'SETTLED' then
    redis.call('ZREM', KEYS[4], req_id)
    local prev_actual = to_num(redis.call('HGET', KEYS[3], 'actual'), 0)
    return {1, 'ALREADY_SETTLED', prev_actual}
end

local kid = to_num(redis.call('HGET', KEYS[3], 'kid'), 0)
local reserved = to_num(redis.call('HGET', KEYS[3], 'reserved'), 0)
local resv_acct_win = redis.call('HGET', KEYS[3], 'acct_p_win') or ''
local resv_key_win = redis.call('HGET', KEYS[3], 'key_p_win') or ''

local key_exists = kid > 0 and redis.call('EXISTS', KEYS[2]) == 1
local key_unlimited = 1
if key_exists then
    key_unlimited = to_num(redis.call('HGET', KEYS[2], 'unlimited'), 1)
end

if state == 'RESERVED' then
    local diff = reserved - actual_cost
    redis.call('HINCRBY', KEYS[1], 'frozen', -reserved)
    redis.call('HINCRBY', KEYS[1], 'avail', diff)

    if resv_acct_win ~= '' and redis.call('HGET', KEYS[1], 'p_win') == resv_acct_win then
        redis.call('HINCRBY', KEYS[1], 'p_frozen', -reserved)
        redis.call('HINCRBY', KEYS[1], 'p_used', actual_cost)
    end

    if key_exists and key_unlimited == 0 then
        redis.call('HINCRBY', KEYS[2], 'frozen', -reserved)
        redis.call('HINCRBY', KEYS[2], 'avail', diff)
    end
    if key_exists and resv_key_win ~= '' and redis.call('HGET', KEYS[2], 'p_win') == resv_key_win then
        redis.call('HINCRBY', KEYS[2], 'p_frozen', -reserved)
        redis.call('HINCRBY', KEYS[2], 'p_used', actual_cost)
    end

    redis.call('HSET', KEYS[3], 'state', 'SETTLED', 'actual', tostring(actual_cost))
    redis.call('EXPIRE', KEYS[3], 3600)
    redis.call('ZREM', KEYS[4], req_id)
    return {1, 'SETTLED', actual_cost}
end

if state == 'RELEASED' then
    -- Late slow stream finished after Reconciler timeout rollback: deduct actual cost directly from avail.
    redis.call('HINCRBY', KEYS[1], 'avail', -actual_cost)
    if resv_acct_win ~= '' and redis.call('HGET', KEYS[1], 'p_win') == resv_acct_win then
        redis.call('HINCRBY', KEYS[1], 'p_used', actual_cost)
    end

    if key_exists and key_unlimited == 0 then
        redis.call('HINCRBY', KEYS[2], 'avail', -actual_cost)
    end
    if key_exists and resv_key_win ~= '' and redis.call('HGET', KEYS[2], 'p_win') == resv_key_win then
        redis.call('HINCRBY', KEYS[2], 'p_used', actual_cost)
    end

    redis.call('HSET', KEYS[3], 'state', 'SETTLED', 'actual', tostring(actual_cost))
    redis.call('EXPIRE', KEYS[3], 3600)
    redis.call('ZREM', KEYS[4], req_id)
    return {1, 'SETTLED_AFTER_RELEASE', actual_cost}
end

redis.call('ZREM', KEYS[4], req_id)
return {0, 'INVALID_STATE', 0}
