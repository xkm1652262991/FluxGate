-- ratelimit_complete.lua
-- KEYS[1]: fg:rl:{t:<tid>}:t_inf
-- KEYS[2]: fg:rl:{t:<tid>}:t_tpm
-- KEYS[3]: fg:rl:{t:<tid>}:k:<kid>:inf
-- KEYS[4]: fg:rl:{t:<tid>}:k:<kid>:tpm
--
-- ARGV[1]: now_ms
-- ARGV[2]: req_id
-- ARGV[3]: actual_completion_tokens
-- ARGV[4]: t_tpm_limit
-- ARGV[5]: k_tpm_limit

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

local function deduct_completion(hash_key, limit, now_ms, comp_tokens)
    if limit <= 0 or comp_tokens <= 0 then
        return
    end
    local prev_tok = limit
    local last_ms = now_ms
    if redis.call('EXISTS', hash_key) == 1 then
        local vals = redis.call('HMGET', hash_key, 'tokens', 'last_ms')
        prev_tok = to_num(vals[1], limit)
        last_ms = to_num(vals[2], now_ms)
    end
    local dt = now_ms - last_ms
    if dt < 0 then dt = 0 end
    local refilled = prev_tok + (dt * limit) / 60000.0
    if refilled > limit then
        refilled = limit
    end
    local next_tok = refilled - comp_tokens
    local floor_val = -2.0 * limit
    if next_tok < floor_val then
        next_tok = floor_val
    end
    redis.call('HSET', hash_key, 'tokens', tostring(next_tok), 'last_ms', tostring(now_ms))
    redis.call('EXPIRE', hash_key, 180)
end

local now_ms = to_num(ARGV[1], 0)
local req_id = tostring(ARGV[2])
local comp_tokens = to_num(ARGV[3], 0)
local t_tpm_limit = to_num(ARGV[4], 0)
local k_tpm_limit = to_num(ARGV[5], 0)

local removed_t = to_num(redis.call('ZREM', KEYS[1], req_id), 0)
local removed_k = to_num(redis.call('ZREM', KEYS[3], req_id), 0)

if (removed_t > 0 or removed_k > 0) and comp_tokens > 0 then
    deduct_completion(KEYS[2], t_tpm_limit, now_ms, comp_tokens)
    deduct_completion(KEYS[4], k_tpm_limit, now_ms, comp_tokens)
end

return {1, removed_t, removed_k}
