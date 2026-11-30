-- quota_release.lua
-- KEYS[1]: fg:q:{t:<tid>}:acct
-- KEYS[2]: fg:q:{t:<tid>}:key:<kid>
-- KEYS[3]: fg:q:{t:<tid>}:resv:<req_id>
-- KEYS[4]: fg:q:{t:<tid>}:inflight
--
-- ARGV[1]: req_id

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
local state = redis.call('HGET', KEYS[3], 'state')
if state == false or state == nil or state ~= 'RESERVED' then
    redis.call('ZREM', KEYS[4], req_id)
    return {1, 'NOOP', 0}
end

local kid = to_num(redis.call('HGET', KEYS[3], 'kid'), 0)
local reserved = to_num(redis.call('HGET', KEYS[3], 'reserved'), 0)
local resv_acct_win = redis.call('HGET', KEYS[3], 'acct_p_win') or ''
local resv_key_win = redis.call('HGET', KEYS[3], 'key_p_win') or ''

redis.call('HINCRBY', KEYS[1], 'frozen', -reserved)
redis.call('HINCRBY', KEYS[1], 'avail', reserved)
if resv_acct_win ~= '' and redis.call('HGET', KEYS[1], 'p_win') == resv_acct_win then
    redis.call('HINCRBY', KEYS[1], 'p_frozen', -reserved)
end

if kid > 0 and redis.call('EXISTS', KEYS[2]) == 1 then
    local unlimited = to_num(redis.call('HGET', KEYS[2], 'unlimited'), 1)
    if unlimited == 0 then
        redis.call('HINCRBY', KEYS[2], 'frozen', -reserved)
        redis.call('HINCRBY', KEYS[2], 'avail', reserved)
    end
    if resv_key_win ~= '' and redis.call('HGET', KEYS[2], 'p_win') == resv_key_win then
        redis.call('HINCRBY', KEYS[2], 'p_frozen', -reserved)
    end
end

redis.call('HSET', KEYS[3], 'state', 'RELEASED', 'actual', '0')
redis.call('EXPIRE', KEYS[3], 3600)
redis.call('ZREM', KEYS[4], req_id)
return {1, 'RELEASED', reserved}
