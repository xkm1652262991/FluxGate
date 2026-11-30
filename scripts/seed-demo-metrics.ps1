param(
  [string]$MySQLExe = "D:\tools\mysql\mysql-8.0.40-winx64\bin\mysql.exe",
  [string]$RedisCliExe = "D:\tools\redis\Redis-8.10.3-Windows-x64-msys2\redis-cli.exe"
)

$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
$dataDir = Join-Path $repoRoot "data"
if (!(Test-Path $dataDir)) {
  New-Item -ItemType Directory -Path $dataDir | Out-Null
}
$sqlPath = Join-Path $dataDir "seed_demo_metrics.sql"

$now = Get-Date
$rand = [System.Random]::new(20261130)

function Escape-SqlString([string]$s) {
  return $s.Replace("\", "\\").Replace("'", "''")
}

$models = @(
  @{ model = "gpt-4o"; endpoint = "/v1/chat/completions"; ch = 1; prov = "openai"; actual = "gpt-4o"; minIn = 180; maxIn = 920; minOut = 120; maxOut = 640; baseTtft = 85; baseCost = 1400 },
  @{ model = "gpt-4o-mini"; endpoint = "/v1/chat/completions"; ch = 1; prov = "openai"; actual = "gpt-4o-mini"; minIn = 120; maxIn = 650; minOut = 90; maxOut = 480; baseTtft = 58; baseCost = 180 },
  @{ model = "deepseek-chat"; endpoint = "/v1/chat/completions"; ch = 1; prov = "openai"; actual = "deepseek-chat"; minIn = 200; maxIn = 1100; minOut = 140; maxOut = 720; baseTtft = 96; baseCost = 420 },
  @{ model = "deepseek-reasoner"; endpoint = "/v1/chat/completions"; ch = 1; prov = "openai"; actual = "deepseek-reasoner"; minIn = 240; maxIn = 880; minOut = 280; maxOut = 1280; baseTtft = 175; baseCost = 1150 },
  @{ model = "claude-3-5-sonnet"; endpoint = "/v1/messages"; ch = 2; prov = "anthropic"; actual = "claude-3-5-sonnet"; minIn = 220; maxIn = 980; minOut = 160; maxOut = 840; baseTtft = 142; baseCost = 4200 },
  @{ model = "claude-3-5-sonnet"; endpoint = "/v1/chat/completions"; ch = 2; prov = "anthropic"; actual = "claude-3-5-sonnet-latest"; minIn = 190; maxIn = 760; minOut = 140; maxOut = 620; baseTtft = 138; baseCost = 3600 },
  @{ model = "text-embedding-3-small"; endpoint = "/v1/embeddings"; ch = 1; prov = "openai"; actual = "text-embedding-3-small"; minIn = 420; maxIn = 2400; minOut = 0; maxOut = 0; baseTtft = 44; baseCost = 24 },
  @{ model = "bge-reranker-v2-m3"; endpoint = "/v1/rerank"; ch = 1; prov = "openai"; actual = "bge-reranker-v2-m3"; minIn = 520; maxIn = 1900; minOut = 0; maxOut = 0; baseTtft = 52; baseCost = 48 },
  @{ model = "dall-e-3"; endpoint = "/v1/images/generations"; ch = 1; prov = "openai"; actual = "dall-e-3"; minIn = 18; maxIn = 64; minOut = 1; maxOut = 2; baseTtft = 320; baseCost = 20000 },
  @{ model = "tts-1"; endpoint = "/v1/audio/speech"; ch = 1; prov = "openai"; actual = "tts-1"; minIn = 48; maxIn = 320; minOut = 9600; maxOut = 24000; baseTtft = 92; baseCost = 1200 },
  @{ model = "whisper-1"; endpoint = "/v1/audio/transcriptions"; ch = 1; prov = "openai"; actual = "whisper-1"; minIn = 4; maxIn = 28; minOut = 32; maxOut = 140; baseTtft = 118; baseCost = 850 }
)

$prompts = @(
  "分析多租户 AI 网关在高并发 SSE 场景下的 Redis Lua 预冻结与异步对账机制。",
  "对比 OpenAI /v1/chat/completions 与 Anthropic /v1/messages 在工具调用协议上的差异。",
  "请总结 P2C + EWMA 动态路由如何根据 TTFT 与 TPOT 自动隔离慢上游节点。",
  "为企业研发部门设计按日/按月自动清零的 LLM 预算配额方案与告警阈值。",
  "生成一套 Kubernetes 下的 FluxGate 无状态多副本横向扩容架构示意描述。",
  "将这段技术文档转换为向量召回索引并按语义相关性执行重排序。"
)

$responses = @(
  "FluxGate 通过 Redis Hash Tag 与 Lua 原子脚本在请求准入阶段预冻结最大可能额度，流结束后按真实 Token 实时结算退补。",
  "已通过标准工具链协议转换并完成本轮多渠道调度，系统首字延迟稳定处于预期区间内。",
  "Peak-EWMA 会以非对称平滑系数持续追踪 TTFT 与 TPOT，当某渠道延迟飙升或连续触发 429 时立即触发冷却退避。",
  "已按企业级网关标准策略完成内容生成与多模态计费审计，所有账本流水保持毫秒级幂等一致性。"
)

# Collect (timestamp, profileWeight) slots chronologically
$slots = New-Object System.Collections.Generic.List[hashtable]

# 1) Past 6 days (d = 5..1 days ago): daytime rhythmic traffic (~50 buckets) so "近 7 天" looks vibrant
for ($d = 5; $d -ge 1; $d--) {
  $dayBase = $now.AddDays(-$d)
  foreach ($hr in @(9, 10, 11, 13, 15, 16, 18, 20, 22)) {
    $slotTime = [DateTime]::new($dayBase.Year, $dayBase.Month, $dayBase.Day, $hr, 15, 0)
    $cnt = if ($hr -in @(10, 15, 16)) { $rand.Next(4, 7) } else { $rand.Next(2, 5) }
    for ($i = 0; $i -lt $cnt; $i++) {
      $ts = $slotTime.AddMinutes($rand.Next(0, 40)).AddSeconds($rand.Next(0, 59))
      $slots.Add(@{ ts = $ts; kind = "hist" })
    }
  }
}

# 2) Past 23..1 hours ago: every single hour populated with smooth enterprise diurnal wave so "近 24 小时" looks great
for ($h = 23; $h -ge 1; $h--) {
  $hourDate = $now.AddHours(-$h)
  $hourStart = [DateTime]::new($hourDate.Year, $hourDate.Month, $hourDate.Day, $hourDate.Hour, 0, 0)
  $hod = $hourStart.Hour
  $baseCount = switch ($hod) {
    { $_ -ge 0 -and $_ -le 6 } { 9; break }
    { $_ -ge 7 -and $_ -le 9 } { 15; break }
    { $_ -ge 10 -and $_ -le 12 } { 22; break }
    13 { 16; break }
    { $_ -ge 14 -and $_ -le 17 } { 28; break }
    { $_ -ge 18 -and $_ -le 21 } { 20; break }
    default { 13 }
  }
  $cnt = [Math]::Max(7, $baseCount + $rand.Next(-3, 5))
  for ($i = 0; $i -lt $cnt; $i++) {
    $ts = $hourStart.AddMinutes($rand.Next(1, 58)).AddSeconds($rand.Next(0, 59))
    $slots.Add(@{ ts = $ts; kind = "day" })
  }
}

# 3) Past 58..1 minutes ago (every 2 minutes): dense minute buckets so "近 1 小时" renders a crisp live curve
for ($m = 58; $m -ge 2; $m -= 2) {
  $minBase = $now.AddMinutes(-$m)
  $cnt = if ($m -in @(42, 30, 18, 10, 4)) { $rand.Next(3, 5) } else { $rand.Next(2, 4) }
  for ($i = 0; $i -lt $cnt; $i++) {
    $ts = $minBase.AddSeconds($rand.Next(0, 55))
    $slots.Add(@{ ts = $ts; kind = "recent" })
  }
}

$sortedSlots = $slots | Sort-Object { $_.ts }

$usageValues = New-Object System.Collections.Generic.List[string]
$ledgerValues = New-Object System.Collections.Generic.List[string]

$seq = 1
foreach ($slot in $sortedSlots) {
  $ts = [DateTime]$slot.ts
  if ($ts -ge $now.AddSeconds(-5)) { continue }

  # Weight Chat/Claude/RAG models higher, plus periodic multimodal image/TTS/STT
  $roll = $rand.Next(0, 100)
  $spec = if ($roll -lt 24) { $models[0] }
    elseif ($roll -lt 40) { $models[1] }
    elseif ($roll -lt 54) { $models[2] }
    elseif ($roll -lt 64) { $models[3] }
    elseif ($roll -lt 78) { $models[4] }
    elseif ($roll -lt 85) { $models[5] }
    elseif ($roll -lt 90) { $models[6] }
    elseif ($roll -lt 94) { $models[7] }
    elseif ($roll -lt 97) { $models[8] }
    elseif ($roll -lt 99) { $models[9] }
    else { $models[10] }

  $reqId = ("demo-seed-{0:D6}-{1}" -f $seq, $ts.ToString("MMddHHmmss"))
  $apiKeyId = if ($rand.Next(0, 10) -lt 7) { 1 } else { 2 }
  $isStream = if ($spec.endpoint -in @("/v1/chat/completions", "/v1/messages") -and $rand.Next(0, 10) -lt 8) { 1 } else { 0 }

  # Mix normal vs P95 tail latency, plus ~3% failover retries and ~2% rejected/error
  $outcomeRoll = $rand.Next(0, 100)
  $statusCode = 200
  $finishStatus = "ok"
  $errorCode = ""
  $errorDetail = ""
  $retryCount = 0
  $chId = $spec.ch
  $prov = $spec.prov
  $promptTok = $rand.Next($spec.minIn, $spec.maxIn + 1)
  $compTok = if ($spec.maxOut -gt $spec.minOut) { $rand.Next($spec.minOut, $spec.maxOut + 1) } else { $spec.minOut }

  # Time-of-day load slight bump on TTFT so latency chart has organic variance
  $peakBump = if ($ts.Hour -ge 14 -and $ts.Hour -le 17) { 35 } elseif ($ts.Hour -ge 10 -and $ts.Hour -le 12) { 20 } else { 0 }
  $tailRoll = $rand.Next(0, 100)
  $ttftMs = if ($tailRoll -lt 84) {
    $spec.baseTtft + $peakBump + $rand.Next(-18, 65)
  } elseif ($tailRoll -lt 96) {
    $spec.baseTtft + $peakBump + $rand.Next(140, 290)
  } else {
    $spec.baseTtft + $peakBump + $rand.Next(310, 520)
  }
  if ($ttftMs -lt 25) { $ttftMs = 25 }
  $genDurationMs = if ($isStream -eq 1 -and $compTok -gt 0) { [Math]::Min(2400, [Math]::Max(45, [int]($compTok * 2.2))) } else { $rand.Next(12, 85) }
  $totalMs = $ttftMs + $genDurationMs

  $costQuota = if ($spec.model -eq "dall-e-3") {
    $compTok * 20000
  } else {
    [Math]::Max(2, [int]($spec.baseCost * (0.65 + $rand.NextDouble() * 0.85)))
  }
  $reservedQuota = [int]([Math]::Ceiling($costQuota * 1.6))

  $attemptsJson = ""
  if ($outcomeRoll -lt 2) {
    # Simulated 429 rate-limit / upstream 503 failure for realistic error logs & SLA ~98%
    if ($rand.Next(0, 2) -eq 0) {
      $statusCode = 429
      $finishStatus = "rejected"
      $errorCode = "RPM_EXCEEDED"
      $errorDetail = "rate limit exceeded: RPM_EXCEEDED"
      $chId = 0
      $prov = ""
      $ttftMs = 0
      $totalMs = 4
      $costQuota = 0
      $reservedQuota = 0
      $compTok = 0
      $attemptsJson = "NULL"
    } else {
      $statusCode = 503
      $finishStatus = "upstream_error"
      $errorCode = "upstream_503"
      $errorDetail = "upstream service temporarily overloaded (503)"
      $retryCount = 2
      $costQuota = 0
      $compTok = 0
      $attemptsJson = "'[{`"attempt`":1,`"channel_id`":1,`"provider`":`"openai`",`"model`":`"$($spec.actual)`",`"status_code`":503,`"latency_ms`":142,`"error`":`"upstream 503`"},{`"attempt`":2,`"channel_id`":2,`"provider`":`"anthropic`",`"model`":`"claude-3-5-sonnet-latest`",`"status_code`":503,`"latency_ms`":168,`"error`":`"upstream 503`"}]'"
    }
  } elseif ($outcomeRoll -lt 6 -and $spec.endpoint -eq "/v1/chat/completions") {
    # Failover retry succeeded on backup channel #2 (Anthropic)
    $retryCount = 1
    $chId = 2
    $prov = "anthropic"
    $ttftMs += 135
    $totalMs += 135
    $attemptsJson = "'[{`"attempt`":1,`"channel_id`":1,`"provider`":`"openai`",`"model`":`"$($spec.actual)`",`"status_code`":503,`"latency_ms`":112,`"error`":`"simulated 503 failover`"},{`"attempt`":2,`"channel_id`":2,`"provider`":`"anthropic`",`"model`":`"claude-3-5-sonnet-latest`",`"status_code`":200,`"latency_ms`":$ttftMs}]'"
  } else {
    $attemptsJson = "'[{`"attempt`":1,`"channel_id`":$chId,`"provider`":`"$prov`",`"model`":`"$($spec.actual)`",`"status_code`":200,`"latency_ms`":$ttftMs}]'"
  }

  $reqSum = Escape-SqlString ($prompts[$rand.Next(0, $prompts.Count)])
  $respSum = if ($statusCode -eq 200) { Escape-SqlString ($responses[$rand.Next(0, $responses.Count)]) } else { "" }
  $tsSql = $ts.ToString("yyyy-MM-dd HH:mm:ss.fff")

  $usageValues.Add("('$reqId',1,$apiKeyId,'$(Escape-SqlString $spec.endpoint)',$chId,'$(Escape-SqlString $prov)','$(Escape-SqlString $spec.model)','$(Escape-SqlString $spec.actual)',$isStream,$statusCode,$promptTok,$compTok,$reservedQuota,$costQuota,$ttftMs,$totalMs,$retryCount,'$finishStatus','$errorCode','$(Escape-SqlString $errorDetail)','$reqSum','$respSum',$attemptsJson,'$tsSql')")
  if ($costQuota -gt 0) {
    $ledgerValues.Add("('$reqId',1,$apiKeyId,1,-$costQuota,$promptTok,$compTok,'$tsSql')")
  }
  $seq++
}

$sb = New-Object System.Text.StringBuilder
[void]$sb.AppendLine("SET NAMES utf8mb4;")
[void]$sb.AppendLine("DELETE FROM usage_logs WHERE request_id LIKE 'demo-seed-%';")
[void]$sb.AppendLine("DELETE FROM quota_ledger WHERE request_id LIKE 'demo-seed-%';")

# Insert in batches of 100
$batchSize = 100
for ($i = 0; $i -lt $usageValues.Count; $i += $batchSize) {
  $end = [Math]::Min($i + $batchSize - 1, $usageValues.Count - 1)
  $chunk = ($usageValues[$i..$end]) -join ",`n"
  [void]$sb.AppendLine("INSERT INTO usage_logs (request_id,tenant_id,api_key_id,endpoint,channel_id,provider_type,requested_model,actual_model,is_stream,status_code,prompt_tokens,completion_tokens,reserved_quota,cost_quota,ttft_ms,total_latency_ms,retry_count,finish_status,error_code,error_detail,request_summary,response_summary,attempts_json,created_at) VALUES")
  [void]$sb.AppendLine($chunk + ";")
}

for ($i = 0; $i -lt $ledgerValues.Count; $i += $batchSize) {
  $end = [Math]::Min($i + $batchSize - 1, $ledgerValues.Count - 1)
  $chunk = ($ledgerValues[$i..$end]) -join ",`n"
  [void]$sb.AppendLine("INSERT INTO quota_ledger (request_id,tenant_id,api_key_id,event_type,delta_quota,prompt_tokens,completion_tokens,created_at) VALUES")
  [void]$sb.AppendLine($chunk + ";")
}

# Reconcile tenant & key used_quota exactly against immutable quota_ledger consume events
[void]$sb.AppendLine("UPDATE tenants t SET t.used_quota = COALESCE((SELECT SUM(-l.delta_quota) FROM quota_ledger l WHERE l.tenant_id = t.id AND l.event_type = 1), 0) WHERE t.id = 1;")
[void]$sb.AppendLine("UPDATE api_keys k SET k.used_quota = COALESCE((SELECT SUM(-l.delta_quota) FROM quota_ledger l WHERE l.api_key_id = k.id AND l.event_type = 1), 0) WHERE k.tenant_id = 1;")

$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($sqlPath, $sb.ToString(), $utf8NoBom)

$sourceCmd = "SOURCE $($sqlPath.Replace('\', '/')); SELECT COUNT(*) AS seeded_logs FROM usage_logs WHERE request_id LIKE 'demo-seed-%'; SELECT used_quota AS tenant1_used_quota FROM tenants WHERE id = 1;"
& $MySQLExe --default-character-set=utf8mb4 -h 127.0.0.1 -P 3306 -u root -pfluxgate_root fluxgate -e $sourceCmd
if ($LASTEXITCODE -ne 0) {
  throw "MySQL seed execution failed with exit code $LASTEXITCODE"
}

if (Test-Path $RedisCliExe) {
  & $RedisCliExe DEL "fg:q:{t:1}:acct" "fg:q:{t:1}:key:1" "fg:q:{t:1}:key:2" | Out-Null
}

Write-Output ("SEED_COMPLETE total_inserted=" + $usageValues.Count)
