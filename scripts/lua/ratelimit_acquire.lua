-- ratelimit_acquire.lua
-- KEYS[1]: fg:rl:{t:<tid>}:t_inf
-- KEYS[2]: fg:rl:{t:<tid>}:t_rpm:<prev_min>
-- KEYS[3]: fg:rl:{t:<tid>}:t_rpm:<curr_min>
-- KEYS[4]: fg:rl:{t:<tid>}:t_tpm
-- KEYS[5]: fg:rl:{t:<tid>}:k:<kid>:inf
-- KEYS[6]: fg:rl:{t:<tid>}:k:<kid>:rpm:<prev_min>
-- KEYS[7]: fg:rl:{t:<tid>}:k:<kid>:rpm:<curr_min>
-- KEYS[8]: fg:rl:{t:<tid>}:k:<kid>:tpm
--
-- ARGV[1]: now_ms
-- ARGV[2]: elapsed_ms_in_min
-- ARGV[3]: req_id
-- ARGV[4]: lease_ms
-- ARGV[5]: est_prompt_tokens
-- ARGV[6]: t_max_inf
-- ARGV[7]: t_rpm_limit
-- ARGV[8]: t_tpm_limit
-- ARGV[9]: k_max_inf
-- ARGV[10]: k_rpm_limit
-- ARGV[11]: k_tpm_limit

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

local function calc_tokens(hash_key, limit, now_ms)
    if limit <= 0 then
        return 0
    end
    if redis.call('EXISTS', hash_key) == 0 then
        return limit
    end
    local vals = redis.call('HMGET', hash_key, 'tokens', 'last_ms')
    local prev_tok = to_num(vals[1], limit)
    local last_ms = to_num(vals[2], now_ms)
    local dt = now_ms - last_ms
    if dt < 0 then
        dt = 0
    end
    local refilled = prev_tok + (dt * limit) / 60000.0
    if refilled > limit then
        refilled = limit
    end
    return refilled
end

local now_ms = to_num(ARGV[1], 0)
local elapsed_ms = to_num(ARGV[2], 0)
if elapsed_ms < 0 then elapsed_ms = 0 end
if elapsed_ms > 60000 then elapsed_ms = 60000 end
local req_id = tostring(ARGV[3])
local lease_ms = to_num(ARGV[4], 300000)
local est_prompt = to_num(ARGV[5], 0)
if est_prompt < 0 then est_prompt = 0 end

local t_max_inf = to_num(ARGV[6], 0)
local t_rpm_limit = to_num(ARGV[7], 0)
local t_tpm_limit = to_num(ARGV[8], 0)
local k_max_inf = to_num(ARGV[9], 0)
local k_rpm_limit = to_num(ARGV[10], 0)
local k_tpm_limit = to_num(ARGV[11], 0)

-- 1. Purge expired zombie in-flight stream leases
local now_str = tostring(now_ms)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now_str)
redis.call('ZREMRANGEBYSCORE', KEYS[5], '-inf', now_str)

local t_inf = to_num(redis.call('ZCARD', KEYS[1]), 0)
local k_inf = to_num(redis.call('ZCARD', KEYS[5]), 0)

-- 2. Read-only validation across all 6 dimensions before mutating state
if t_max_inf > 0 and t_inf >= t_max_inf then
    return {0, 'TENANT_INFLIGHT_EXCEEDED', 2, k_inf}
end
if k_max_inf > 0 and k_inf >= k_max_inf then
    return {0, 'KEY_INFLIGHT_EXCEEDED', 2, k_inf}
end

local prev_weight = (60000.0 - elapsed_ms) / 60000.0
if prev_weight < 0 then prev_weight = 0 end

if t_rpm_limit > 0 then
    local t_prev = to_num(redis.call('GET', KEYS[2]), 0)
    local t_curr = to_num(redis.call('GET', KEYS[3]), 0)
    local t_est = t_prev * prev_weight + t_curr
    if (t_est + 1.0) > t_rpm_limit then
        local retry = math.max(1, math.ceil((60000.0 - elapsed_ms) / 1000.0))
        return {0, 'TENANT_RPM_EXCEEDED', retry, k_inf}
    end
end

if k_rpm_limit > 0 then
    local k_prev = to_num(redis.call('GET', KEYS[6]), 0)
    local k_curr = to_num(redis.call('GET', KEYS[7]), 0)
    local k_est = k_prev * prev_weight + k_curr
    if (k_est + 1.0) > k_rpm_limit then
        local retry = math.max(1, math.ceil((60000.0 - elapsed_ms) / 1000.0))
        return {0, 'KEY_RPM_EXCEEDED', retry, k_inf}
    end
end

local t_tok = calc_tokens(KEYS[4], t_tpm_limit, now_ms)
if t_tpm_limit > 0 and (est_prompt > t_tpm_limit or t_tok < est_prompt) then
    local deficit = est_prompt - t_tok
    local retry = math.max(1, math.ceil((deficit * 60000.0) / (t_tpm_limit * 1000.0)))
    return {0, 'TENANT_TPM_EXCEEDED', retry, k_inf}
end

local k_tok = calc_tokens(KEYS[8], k_tpm_limit, now_ms)
if k_tpm_limit > 0 and (est_prompt > k_tpm_limit or k_tok < est_prompt) then
    local deficit = est_prompt - k_tok
    local retry = math.max(1, math.ceil((deficit * 60000.0) / (k_tpm_limit * 1000.0)))
    return {0, 'KEY_TPM_EXCEEDED', retry, k_inf}
end

-- 3. Commit all mutations atomically
local expire_at = now_ms + lease_ms
redis.call('ZADD', KEYS[1], expire_at, req_id)
redis.call('PEXPIRE', KEYS[1], lease_ms + 60000)

redis.call('ZADD', KEYS[5], expire_at, req_id)
redis.call('PEXPIRE', KEYS[5], lease_ms + 60000)

if t_rpm_limit > 0 then
    redis.call('INCR', KEYS[3])
    redis.call('EXPIRE', KEYS[3], 180)
end
if k_rpm_limit > 0 then
    redis.call('INCR', KEYS[7])
    redis.call('EXPIRE', KEYS[7], 180)
end

if t_tpm_limit > 0 then
    redis.call('HSET', KEYS[4], 'tokens', tostring(t_tok - est_prompt), 'last_ms', tostring(now_ms))
    redis.call('EXPIRE', KEYS[4], 180)
end
if k_tpm_limit > 0 then
    redis.call('HSET', KEYS[8], 'tokens', tostring(k_tok - est_prompt), 'last_ms', tostring(now_ms))
    redis.call('EXPIRE', KEYS[8], 180)
end

local new_k_inf = to_num(redis.call('ZCARD', KEYS[5]), k_inf + 1)
return {1, 'OK', 0, new_k_inf}
