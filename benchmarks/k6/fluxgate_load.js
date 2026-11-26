import http from 'k6/http';
import { check, sleep } from 'k6';
import { Trend, Rate } from 'k6/metrics';

const ttftTrend = new Trend('fluxgate_ttft_ms');
const reservedTrend = new Trend('fluxgate_reserved_quota');
const successRate = new Rate('fluxgate_success_rate');

export const options = {
  scenarios: {
    burst_overdraft_and_throughput: {
      executor: 'ramping-vus',
      startVUs: 20,
      stages: [
        { duration: '10s', target: 100 },
        { duration: '20s', target: 200 },
        { duration: '5s', target: 0 },
      ],
    },
  },
  thresholds: {
    http_req_failed: ['rate<0.01'],
    http_req_duration: ['p(95)<500'],
  },
};

const BASE_URL = __ENV.BASE_URL || 'http://127.0.0.1:8080';
const API_KEY = __ENV.API_KEY || 'sk-fg-replace-with-key';
const MODEL = __ENV.MODEL || 'gpt-4o';

export default function () {
  const payload = JSON.stringify({
    model: MODEL,
    stream: true,
    max_tokens: 16,
    stream_options: { include_usage: true },
    messages: [{ role: 'user', content: 'Benchmark streaming request through FluxGate.' }],
  });

  const res = http.post(`${BASE_URL}/v1/chat/completions`, payload, {
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${API_KEY}`,
    },
    timeout: '15s',
  });

  const ok = check(res, {
    'status is 200': (r) => r.status === 200,
    'has DONE frame': (r) => r.body && r.body.includes('[DONE]'),
  });
  successRate.add(ok);

  const ttft = Number(res.headers['X-Fluxgate-Ttft-Ms'] || 0);
  if (ttft > 0) ttftTrend.add(ttft);

  const resv = Number(res.headers['X-Fluxgate-Reserved-Quota'] || 0);
  if (resv > 0) reservedTrend.add(resv);

  sleep(0.05);
}
