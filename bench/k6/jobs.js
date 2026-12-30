import http from 'k6/http';
import { check, sleep } from 'k6';
import { Trend } from 'k6/metrics';

const BASE_URL = (__ENV.BASE_URL || '').replace(/\/+$/, '');
const API_KEY = __ENV.API_KEY || '';
if (!BASE_URL) {
  throw new Error('BASE_URL is required (for example https://sandbox.example.com)');
}
// The load test creates real jobs, so it refuses to target anything but a
// local address unless ALLOW_NON_LOCAL=true is set explicitly.
const LOCAL_HOSTS = new Set(['localhost', '127.0.0.1', '::1']);
function hostOf(url) {
  const match = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\/([^/?#]*)/.exec(url);
  if (!match) {
    throw new Error(`BASE_URL must be a valid URL (got ${url})`);
  }
  let authority = match[1];
  const at = authority.lastIndexOf('@');
  if (at >= 0) {
    authority = authority.slice(at + 1);
  }
  if (authority.startsWith('[')) {
    const end = authority.indexOf(']');
    if (end < 0) {
      throw new Error(`BASE_URL must be a valid URL (got ${url})`);
    }
    return authority.slice(1, end).toLowerCase();
  }
  const colon = authority.lastIndexOf(':');
  if (colon >= 0) {
    authority = authority.slice(0, colon);
  }
  if (!authority) {
    throw new Error(`BASE_URL must be a valid URL (got ${url})`);
  }
  return authority.toLowerCase();
}
function assertSafeTarget(url) {
  const host = hostOf(url);
  if (!LOCAL_HOSTS.has(host) && __ENV.ALLOW_NON_LOCAL !== 'true') {
    throw new Error(
      `refusing to run against non-local BASE_URL host ${host}; set ALLOW_NON_LOCAL=true to target a deployed environment`
    );
  }
}
assertSafeTarget(BASE_URL);
if (!API_KEY) {
  throw new Error('API_KEY is required');
}

// The default is the multi-arch manifest-list digest of alpine:3.20, not an
// amd64-only digest, so the same script runs against the ARM workers.
const IMAGE =
  __ENV.IMAGE ||
  'alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc';
function positiveNumber(name, fallback) {
  const raw = __ENV[name];
  if (raw === undefined || raw === '') {
    return fallback;
  }
  const value = Number(raw);
  if (!Number.isFinite(value) || value <= 0) {
    throw new Error(`${name} must be a positive number (got ${raw})`);
  }
  return value;
}

const RATE = positiveNumber('RATE', 8);
const ITERATIONS = positiveNumber('ITERATIONS', 1000);
const POLL_TIMEOUT_MS = positiveNumber('POLL_TIMEOUT_MS', 120000);
const POLL_INTERVAL_MS = positiveNumber('POLL_INTERVAL_MS', 100);

const postDuration = new Trend('post_jobs_duration', true);
const getDuration = new Trend('get_job_duration', true);
const queueToMarkedRunning = new Trend('queue_to_marked_running', true);

const body = JSON.stringify({
  image: IMAGE,
  argv: ['sh', '-c', 'true'],
  timeout_seconds: 30,
  max_attempts: 1,
});

export const options = {
  scenarios: {
    jobs: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: `${ITERATIONS / RATE}s`,
      preAllocatedVUs: Number(__ENV.PRE_ALLOCATED_VUS || 20),
      maxVUs: Number(__ENV.MAX_VUS || 100),
      gracefulStop: '120s',
    },
  },
  thresholds: {
    http_req_failed: ['rate==0'],
    checks: ['rate==1'],
    iterations: [`count==${ITERATIONS}`],
  },
  summaryTrendStats: ['avg', 'min', 'med', 'p(50)', 'p(90)', 'p(95)', 'p(99)', 'max'],
};

function idempotencyKey() {
  const suffix = Math.random().toString(36).slice(2, 10);
  return `bench-${__VU}-${__ITER}-${Date.now()}-${suffix}`;
}

function authHeaders(extra) {
  return Object.assign(
    {
      Authorization: `Bearer ${API_KEY}`,
    },
    extra
  );
}

export default function () {
  const postRes = http.post(`${BASE_URL}/v1/jobs`, body, {
    headers: authHeaders({
      'Content-Type': 'application/json',
      'Idempotency-Key': idempotencyKey(),
    }),
    tags: { name: 'POST /v1/jobs' },
    timeout: '10s',
  });
  postDuration.add(postRes.timings.duration);

  if (
    !check(postRes, {
      'POST /v1/jobs is 201': (r) => r.status === 201,
    })
  ) {
    return;
  }

  let id;
  try {
    id = postRes.json('id');
  } catch (e) {
    check(false, { 'POST /v1/jobs returns a JSON job id': () => false });
    return;
  }
  if (!id) {
    check(false, { 'POST /v1/jobs returns a JSON job id': () => false });
    return;
  }

  const deadline = Date.now() + POLL_TIMEOUT_MS;
  let terminal = null;
  while (Date.now() < deadline) {
    const getRes = http.get(`${BASE_URL}/v1/jobs/${id}`, {
      headers: authHeaders({}),
      tags: { name: 'GET /v1/jobs/{id}' },
      timeout: '10s',
    });
    getDuration.add(getRes.timings.duration);

    if (
      !check(getRes, {
        'GET /v1/jobs/{id} is 200': (r) => r.status === 200,
      })
    ) {
      return;
    }

    let current = null;
    try {
      current = getRes.json();
    } catch (e) {
      check(false, { 'GET /v1/jobs/{id} returns JSON': () => false });
      return;
    }
    if (current && (current.status === 'succeeded' || current.status === 'failed')) {
      terminal = current;
      break;
    }
    sleep(POLL_INTERVAL_MS / 1000);
  }

  if (!terminal) {
    check(false, { 'job reaches a terminal status': () => false });
    return;
  }
  check(true, { 'job reaches a terminal status': () => true });
  check(terminal.status === 'succeeded', {
    'job status is succeeded': () => terminal.status === 'succeeded',
  });

  if (terminal.created_at && terminal.started_at) {
    const queueMs = Date.parse(terminal.started_at) - Date.parse(terminal.created_at);
    if (Number.isFinite(queueMs) && queueMs >= 0) {
      queueToMarkedRunning.add(queueMs);
    }
  }
}
