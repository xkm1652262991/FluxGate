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
-- ARGV[6]: day_win (YYYYMMDD)
-- ARGV[7]: month_win (YYYYMM)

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
local day_win = tostring(ARGV[6] or '')
local month_win = tostring(ARGV[7] or '')

local function resolve_win(p)
    if p == 'daily' then
        return day_win
    elseif p == 'monthly' then
        return month_win
    end
    return ''
end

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

-- Check tenant periodic daily/monthly budget before mutating state.
local acct_p_period = redis.call('HGET', KEYS[1], 'p_period') or 'none'
local acct_p_limit = to_num(redis.call('HGET', KEYS[1], 'p_limit'), 0)
local acct_win = ''
local acct_rolled = false
if acct_p_limit > 0 and day_win ~= '' then
    acct_win = resolve_win(acct_p_period)
    if acct_win ~= '' then
        local cur_win = redis.call('HGET', KEYS[1], 'p_win')
        local acct_p_used = 0
        local acct_p_frozen = 0
        if cur_win ~= acct_win then
            acct_rolled = true
        else
            acct_p_used = to_num(redis.call('HGET', KEYS[1], 'p_used'), 0)
            acct_p_frozen = to_num(redis.call('HGET', KEYS[1], 'p_frozen'), 0)
        end
        if (acct_p_used + acct_p_frozen + reserve_amt) > acct_p_limit then
            local rem = acct_p_limit - acct_p_used - acct_p_frozen
            if rem < 0 then rem = 0 end
            return {0, 'TENANT_BUDGET_EXCEEDED', rem}
        end
    end
end

-- Check API key periodic daily/monthly budget (applies even when lifetime pool is unlimited).
local key_win = ''
local key_p_limit = 0
local key_rolled = false
if kid > 0 and day_win ~= '' then
    local key_p_period = redis.call('HGET', KEYS[2], 'p_period') or 'none'
    key_p_limit = to_num(redis.call('HGET', KEYS[2], 'p_limit'), 0)
    if key_p_limit > 0 then
        key_win = resolve_win(key_p_period)
        if key_win ~= '' then
            local cur_key_win = redis.call('HGET', KEYS[2], 'p_win')
            local key_p_used = 0
            local key_p_frozen = 0
            if cur_key_win ~= key_win then
                key_rolled = true
            else
                key_p_used = to_num(redis.call('HGET', KEYS[2], 'p_used'), 0)
                key_p_frozen = to_num(redis.call('HGET', KEYS[2], 'p_frozen'), 0)
            end
            if (key_p_used + key_p_frozen + reserve_amt) > key_p_limit then
                local rem = key_p_limit - key_p_used - key_p_frozen
                if rem < 0 then rem = 0 end
                return {0, 'KEY_BUDGET_EXCEEDED', rem}
            end
        end
    end
end

-- All admission checks passed; perform atomic deductions.
redis.call('HINCRBY', KEYS[1], 'avail', -reserve_amt)
redis.call('HINCRBY', KEYS[1], 'frozen', reserve_amt)
if acct_win ~= '' then
    if acct_rolled then
        redis.call('HSET', KEYS[1], 'p_win', acct_win, 'p_used', '0', 'p_frozen', tostring(reserve_amt))
    else
        redis.call('HINCRBY', KEYS[1], 'p_frozen', reserve_amt)
    end
end

if kid > 0 and unlimited == 0 then
    redis.call('HINCRBY', KEYS[2], 'avail', -reserve_amt)
    redis.call('HINCRBY', KEYS[2], 'frozen', reserve_amt)
end
if kid > 0 and key_win ~= '' then
    if key_rolled then
        redis.call('HSET', KEYS[2], 'p_win', key_win, 'p_used', '0', 'p_frozen', tostring(reserve_amt))
    else
        redis.call('HINCRBY', KEYS[2], 'p_frozen', reserve_amt)
    end
end

redis.call('HSET', KEYS[3],
    'kid', tostring(kid),
    'reserved', tostring(reserve_amt),
    'actual', '0',
    'state', 'RESERVED',
    'ts_ms', tostring(now_ms),
    'acct_p_win', acct_win,
    'key_p_win', key_win
)
redis.call('EXPIRE', KEYS[3], 86400)
redis.call('ZADD', KEYS[4], now_ms + lease_ms, req_id)

return {1, 'RESERVED', reserve_amt}
