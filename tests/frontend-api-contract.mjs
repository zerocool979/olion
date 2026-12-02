import assert from 'node:assert/strict';

const base = process.env.API_BASE || 'http://localhost:18080/api/v1';
const email = process.env.TEST_EMAIL || 'e2e_14dadd67@example.com';
const password = process.env.TEST_PASSWORD || 'Password123!';

async function req(path, opts={}) {
  const res = await fetch(base + path, {
    ...opts,
    headers: { 'Content-Type': 'application/json', ...(opts.headers||{}) },
  });
  const text = await res.text();
  let body; try { body = JSON.parse(text); } catch { body = text; }
  return { status: res.status, body, headers: res.headers };
}

function ok(name, cond) { if (!cond) throw new Error('FAIL: '+name); console.log('PASS:', name); }

const login = await req('/auth/login', { method:'POST', body: JSON.stringify({ email, password }) });
ok('login 200', login.status === 200);
ok('login has accessToken', !!(login.body?.data?.access_token || login.body?.data?.accessToken));
ok('login envelope has meta.requestId', !!(login.body?.meta?.requestId || login.body?.meta?.request_id));
const token = login.body.data.access_token || login.body.data.accessToken;
const auth = { Authorization: `Bearer ${token}` };

const cats = await req('/categories');
ok('categories 200', cats.status === 200);
ok('categories data array', Array.isArray(cats.body?.data));

const list = await req('/discussions?page=1&pageSize=5');
ok('discussions 200', list.status === 200);
ok('discussions data array', Array.isArray(list.body?.data));
ok('discussions meta.page exists', !!list.body?.meta?.page);

const create = await req('/discussions', { method:'POST', headers: auth, body: JSON.stringify({ title:'Contract test', content:'Testing frontend API contract.', category_id: cats.body.data[0].id, mode:'INFORMATIF', discipline:'BEBAS' }) });
ok('create discussion 201', create.status === 201);
ok('create has data.id', !!create.body?.data?.id);

const overview = await req('/analytics/overview?from=2026-12-01&to=2026-12-03', { headers: auth });
ok('analytics overview 200', overview.status === 200);
ok('overview has data', !!overview.body?.data);
ok('overview has discussions_created', typeof overview.body?.data?.discussions_created === 'number');

for (const p of ['/analytics/activity/daily?from=2026-12-01&to=2026-12-03','/analytics/moderation/daily?from=2026-12-01&to=2026-12-03','/analytics/pipeline/errors?page=1&pageSize=5','/analytics/logs?page=1&pageSize=5']) {
  const r = await req(p, { headers: auth });
  ok(`${p} 200`, r.status === 200);
  ok(`${p} has data`, r.body?.data !== undefined);
}

console.log('ALL PASS');
