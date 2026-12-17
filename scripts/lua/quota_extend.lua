-- quota_extend.lua
-- Atomically adds incremental reservation quota (delta_amt) and extends the inflight lease TTL
-- for long-running streaming requests, preventing both mid-stream overdraft and premature orphan expiry.
--
-- KEYS[1]: fg:q:{t:<tid>}:acct
-- KEYS[2]: fg:q:{t:<tid>}:key:<kid>
-- KEYS[3]: fg:q:{t:<tid>}:resv:<req_id>
-- KEYS[4]: fg:q:{t:<tid>}:inflight
--
-- ARGV[1]: req_id
-- ARGV[2]: delta_amt (0 = lease renewal only)
-- ARGV[3]: now_ms
-- ARGV[4]: lease_ms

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
local delta_amt = to_num(ARGV[2], 0)
if delta_amt < 0 then delta_amt = 0 end
local now_ms = to_num(ARGV[3], 0)
local lease_ms = to_num(ARGV[4], 300000)

local state = redis.call('HGET', KEYS[3], 'state')
if state ~= 'RESERVED' then
    return {0, 'NOT_RESERVED', 0}
end

local kid = to_num(redis.call('HGET', KEYS[3], 'kid'), 0)
local cur_reserved = to_num(redis.call('HGET', KEYS[3], 'reserved'), 0)
local resv_acct_win = redis.call('HGET', KEYS[3], 'acct_p_win') or ''
local resv_key_win = redis.call('HGET', KEYS[3], 'key_p_win') or ''

local key_exists = kid > 0 and redis.call('EXISTS', KEYS[2]) == 1
local key_unlimited = 1
if key_exists then
    key_unlimited = to_num(redis.call('HGET', KEYS[2], 'unlimited'), 1)
end

if delta_amt > 0 then
    local acct_avail = to_num(redis.call('HGET', KEYS[1], 'avail'), 0)
    if acct_avail < delta_amt then
        return {0, 'TENANT_INSUFFICIENT_QUOTA', acct_avail}
    end

    if key_exists and key_unlimited == 0 then
        local key_avail = to_num(redis.call('HGET', KEYS[2], 'avail'), 0)
        if key_avail < delta_amt then
            return {0, 'KEY_INSUFFICIENT_QUOTA', key_avail}
        end
    end

    -- Check tenant periodic budget if still in the same budget window.
    if resv_acct_win ~= '' and redis.call('HGET', KEYS[1], 'p_win') == resv_acct_win then
        local acct_p_limit = to_num(redis.call('HGET', KEYS[1], 'p_limit'), 0)
        if acct_p_limit > 0 then
            local p_used = to_num(redis.call('HGET', KEYS[1], 'p_used'), 0)
            local p_frozen = to_num(redis.call('HGET', KEYS[1], 'p_frozen'), 0)
            if (p_used + p_frozen + delta_amt) > acct_p_limit then
                local rem = acct_p_limit - p_used - p_frozen
                if rem < 0 then rem = 0 end
                return {0, 'TENANT_BUDGET_EXCEEDED', rem}
            end
        end
    end

    -- Check API key periodic budget if still in the same budget window.
    if key_exists and resv_key_win ~= '' and redis.call('HGET', KEYS[2], 'p_win') == resv_key_win then
        local key_p_limit = to_num(redis.call('HGET', KEYS[2], 'p_limit'), 0)
        if key_p_limit > 0 then
            local p_used = to_num(redis.call('HGET', KEYS[2], 'p_used'), 0)
            local p_frozen = to_num(redis.call('HGET', KEYS[2], 'p_frozen'), 0)
            if (p_used + p_frozen + delta_amt) > key_p_limit then
                local rem = key_p_limit - p_used - p_frozen
                if rem < 0 then rem = 0 end
                return {0, 'KEY_BUDGET_EXCEEDED', rem}
            end
        end
    end

    -- All checks passed; commit incremental freeze atomically.
    redis.call('HINCRBY', KEYS[1], 'avail', -delta_amt)
    redis.call('HINCRBY', KEYS[1], 'frozen', delta_amt)
    if resv_acct_win ~= '' and redis.call('HGET', KEYS[1], 'p_win') == resv_acct_win then
        redis.call('HINCRBY', KEYS[1], 'p_frozen', delta_amt)
    end

    if key_exists and key_unlimited == 0 then
        redis.call('HINCRBY', KEYS[2], 'avail', -delta_amt)
        redis.call('HINCRBY', KEYS[2], 'frozen', delta_amt)
    end
    if key_exists and resv_key_win ~= '' and redis.call('HGET', KEYS[2], 'p_win') == resv_key_win then
        redis.call('HINCRBY', KEYS[2], 'p_frozen', delta_amt)
    end

    cur_reserved = redis.call('HINCRBY', KEYS[3], 'reserved', delta_amt)
end

-- Renew inflight lease so long-running healthy streams are never treated as orphans.
redis.call('EXPIRE', KEYS[3], 86400)
redis.call('ZADD', KEYS[4], now_ms + lease_ms, req_id)

return {1, 'EXTENDED', cur_reserved}
