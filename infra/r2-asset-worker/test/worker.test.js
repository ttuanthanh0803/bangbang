import assert from 'node:assert/strict';
import test from 'node:test';

import { handleRequest } from '../src/index.js';

function makeCache() {
  const store = new Map();
  return {
    store,
    async match(req) {
      const hit = store.get(req.url);
      return hit ? hit.clone() : undefined;
    },
    async put(req, res) {
      store.set(req.url, res);
    },
  };
}

function makeCtx() {
  const pending = [];
  return { pending, waitUntil: (p) => pending.push(Promise.resolve(p)) };
}

function makeBucket(initial = {}) {
  const objects = new Map(Object.entries(initial));
  const puts = [];
  return {
    objects,
    puts,
    async get(key) {
      if (!objects.has(key)) return null;
      const data = objects.get(key);
      return { body: data, size: data.length, httpEtag: '"e1"', writeHttpMetadata() {} };
    },
    async head(key) {
      if (!objects.has(key)) return null;
      return { size: objects.get(key).length, httpEtag: '"e1"', writeHttpMetadata() {} };
    },
    async put(key, bytes, opts) {
      puts.push({ key, bytes, opts });
      objects.set(key, bytes);
    },
  };
}

function setup({ env = {}, bucket = makeBucket(), fetcher } = {}) {
  const calls = [];
  const cache = makeCache();
  const ctx = makeCtx();
  const f = fetcher ?? (async () => new Response('origin', { status: 200 }));
  const wrapped = async (req, init) => {
    calls.push(typeof req === 'string' ? req : req.url);
    return f(req, init);
  };
  const fullEnv = {
    ASSETS_BUCKET: bucket,
    ENABLE_UPSTREAM_FALLBACK: 'true',
    UPSTREAM_FALLBACK_URL: 'https://netzone.example',
    ...env,
  };
  const run = async (path, init) => {
    const res = await handleRequest(new Request('https://game.example' + path, init), fullEnv, ctx, {
      cache,
      fetcher: wrapped,
    });
    await Promise.all(ctx.pending);
    return res;
  };
  return { run, calls, cache, bucket };
}

test('non-asset requests and websockets pass through to origin', async () => {
  const { run, calls, bucket } = setup();
  const js = await run('/html5/app.js');
  assert.equal(await js.text(), 'origin');
  const ws = await run('/html5/ws', { headers: { Upgrade: 'websocket' } });
  assert.equal(await ws.text(), 'origin');
  const cub = await run('/rez/server.cub');
  assert.equal(await cub.text(), 'origin');
  const listCub = await run('/rez/serverList.cub');
  assert.equal(await listCub.text(), 'origin');
  assert.equal(calls.length, 4);
  assert.equal(bucket.puts.length, 0);
});

test('edge cache hit returns without R2 or origin', async () => {
  const bucket = makeBucket();
  const { run, calls, cache } = setup({ bucket });
  cache.store.set('https://game.example/rez/a.png', new Response('cached', { status: 200 }));
  const res = await run('/rez/a.png');
  assert.equal(await res.text(), 'cached');
  assert.equal(calls.length, 0);
});

test('R2 hit sets source header and populates edge cache', async () => {
  const bucket = makeBucket({ 'rez/a.png': new TextEncoder().encode('png-bytes') });
  const { run, calls, cache } = setup({ bucket });
  const res = await run('/rez/a.png');
  assert.equal(res.status, 200);
  assert.equal(res.headers.get('X-Asset-Source'), 'r2');
  assert.equal(res.headers.get('Content-Type'), 'image/png');
  assert.equal(await res.text(), 'png-bytes');
  assert.equal(calls.length, 0);
  assert.ok(cache.store.has('https://game.example/rez/a.png'));
});

test('R2 miss falls back upstream and writes through to R2', async () => {
  const bucket = makeBucket();
  const { run, calls, cache } = setup({
    bucket,
    fetcher: async () =>
      new Response('upstream-png', { status: 200, headers: { 'Content-Type': 'image/png' } }),
  });
  const res = await run('/rez/zh_CN/missing.png');
  assert.equal(res.status, 200);
  assert.equal(res.headers.get('X-Asset-Source'), 'fallback');
  assert.equal(await res.text(), 'upstream-png');
  assert.deepEqual(calls, ['https://netzone.example/rez/zh_CN/missing.png']);
  assert.equal(bucket.puts.length, 1);
  assert.equal(bucket.puts[0].key, 'rez/zh_CN/missing.png');
  assert.ok(cache.store.has('https://game.example/rez/zh_CN/missing.png'));
});

test('fallback disabled returns 404 without calling upstream', async () => {
  const { run, calls } = setup({ env: { ENABLE_UPSTREAM_FALLBACK: 'false' } });
  const res = await run('/rez/zh_CN/missing.png');
  assert.equal(res.status, 404);
  assert.equal(calls.length, 0);
});

test('non-whitelisted fallback path is never sent upstream', async () => {
  const { run, calls } = setup();
  const res = await run('/html5/assets_m6/missing.png');
  assert.equal(res.status, 404);
  assert.equal(calls.length, 0);
});

test('oversized fallback payload is rejected and not stored', async () => {
  const bucket = makeBucket();
  const { run } = setup({
    bucket,
    env: { MAX_FALLBACK_BYTES: '8' },
    fetcher: async () => new Response('0123456789abcdef', { status: 200 }),
  });
  const res = await run('/rez/huge.png');
  assert.equal(res.status, 404);
  assert.equal(bucket.puts.length, 0);
});

test('missing xml returns empty config', async () => {
  const { run } = setup({ fetcher: async () => new Response('no', { status: 404 }) });
  const res = await run('/rez/missing.xml');
  assert.equal(res.status, 200);
  assert.match(await res.text(), /<localDatas><\/localDatas>/);
});

test('path traversal is rejected', async () => {
  const { run, calls } = setup();
  // Note: the URL parser already resolves "/rez/%2e%2e/x" to "/x" before the Worker sees it.
  for (const path of ['/rez/a..b/secret.png', '/rez/%zz.png', '/rez/%252e%252e/x..png']) {
    const res = await run(path);
    assert.equal(res.status, 400, path);
  }
  assert.equal(calls.length, 0);
});

test('missing battle PNG and SWF return valid non-blocking empty fallbacks without R2 write', async () => {
  const bucket = makeBucket();
  const { run } = setup({
    bucket,
    fetcher: async () => new Response('no', { status: 404 }),
  });

  const pngRes = await run('/rez/zh_CN/tank/bullet/missing_bullet.png');
  assert.equal(pngRes.status, 200);
  assert.equal(pngRes.headers.get('X-Asset-Source'), 'empty-fallback');
  assert.equal(pngRes.headers.get('Content-Type'), 'image/png');
  const pngBytes = new Uint8Array(await pngRes.arrayBuffer());
  assert.equal(pngBytes[0], 0x89);
  assert.equal(pngBytes[1], 0x50);

  const swfRes = await run('/rez/zh_CN/swf/skills/missing_blow.swf');
  assert.equal(swfRes.status, 200);
  assert.equal(swfRes.headers.get('X-Asset-Source'), 'empty-fallback');
  assert.equal(swfRes.headers.get('Content-Type'), 'application/x-shockwave-flash');
  const swfBytes = new Uint8Array(await swfRes.arrayBuffer());
  assert.equal(swfBytes[0], 0x46); // 'F'
  assert.equal(swfBytes[1], 0x57); // 'W'
  assert.equal(swfBytes[2], 0x53); // 'S'
  assert.equal(bucket.puts.length, 0);
});
