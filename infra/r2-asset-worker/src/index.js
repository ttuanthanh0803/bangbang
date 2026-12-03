// Cloudflare Worker: Edge Cache -> R2 -> opt-in upstream fallback (write-through into R2).
// Non-asset requests (JS/CSS/HTML, WebSocket, API) are passed straight to the origin.

const EMPTY_XML =
  '<?xml version="1.0" encoding="utf-8"?><config><localDatas></localDatas></config>';
const EMPTY_PNG = Uint8Array.from(
  atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAC0lEQVR42mNgAAIAAAUAAen63NgAAAAASUVORK5CYII='),
  (c) => c.charCodeAt(0)
);
const EMPTY_SWF = Uint8Array.from(atob('RldTChkAAAB4AATiAAATiAAAGAEAQAAAAA=='), (c) =>
  c.charCodeAt(0)
);
const DEFAULT_MAX_FALLBACK_BYTES = 20 * 1024 * 1024;

function isBattleFallbackAssetPath(path) {
  return (
    path.startsWith('/rez/zh_CN/tank/') ||
    path.startsWith('/rez/zh_CN/swf/') ||
    path.startsWith('/rez/zh_CN/avatar/micro/')
  );
}

function emptyBattleFallback(decodedPath, isHead) {
  if (!isBattleFallbackAssetPath(decodedPath)) return null;
  const ext = extOf(decodedPath);
  let body = null;
  let contentType = '';
  if (ext === '.png' || ext === '.jpg' || ext === '.jpeg') {
    body = EMPTY_PNG;
    contentType = 'image/png';
  } else if (ext === '.swf') {
    body = EMPTY_SWF;
    contentType = 'application/x-shockwave-flash';
  }
  if (!body) return null;
  return new Response(isHead ? null : body, {
    status: 200,
    headers: {
      'Content-Type': contentType,
      'Content-Length': String(body.byteLength),
      'Cache-Control': 'public, max-age=60',
      'X-Asset-Source': 'empty-fallback',
    },
  });
}

const CONTENT_TYPES = {
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.webp': 'image/webp',
  '.gif': 'image/gif',
  '.mp3': 'audio/mpeg',
  '.json': 'application/json; charset=utf-8',
  '.xml': 'application/xml; charset=utf-8',
  '.swf': 'application/x-shockwave-flash',
  '.wasm': 'application/wasm',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.dat': 'application/octet-stream',
  '.swz': 'application/octet-stream',
  '.cub': 'application/octet-stream',
};

function extOf(path) {
  const name = path.slice(path.lastIndexOf('/') + 1);
  const dot = name.lastIndexOf('.');
  return dot < 0 ? '' : name.slice(dot).toLowerCase();
}

export function guessContentType(path) {
  return CONTENT_TYPES[extOf(path)] || 'application/octet-stream';
}

function isAdminOrApi(path) {
  return (
    path === '/admin' ||
    path.startsWith('/admin/') ||
    path === '/api' ||
    path.startsWith('/api/')
  );
}

const DYNAMIC_FLASH_CUBS = new Set(['/rez/server.cub', '/rez/serverList.cub']);

export function isR2AssetPath(path) {
  if (isAdminOrApi(path) || DYNAMIC_FLASH_CUBS.has(path)) return false;
  if (
    path.startsWith('/rez/') ||
    path.startsWith('/assets/') ||
    path.startsWith('/html5/assets/') ||
    path.startsWith('/html5/assets_') ||
    path.startsWith('/html5/vendor_m82/')
  ) {
    return true;
  }
  if (path.startsWith('/html5/')) {
    const rest = path.slice('/html5/'.length);
    return !rest.includes('/') && rest.endsWith('_catalog.json');
  }
  if (path === '/mdlist.xml') return true;
  const top = path.replace(/^\/+/, '');
  if (top.includes('/')) return false;
  return ['.dat', '.swf', '.swz', '.cub'].includes(extOf(top));
}

export function isFallbackAssetPath(path) {
  if (
    isAdminOrApi(path) ||
    DYNAMIC_FLASH_CUBS.has(path) ||
    path === '/html5' ||
    path.startsWith('/html5/')
  ) {
    return false;
  }
  if (path.startsWith('/rez/')) return true;
  return ['.swf', '.png', '.jpg', '.dat', '.cub', '.xml'].includes(extOf(path));
}

async function readLimited(resp, maxBytes) {
  const declared = Number(resp.headers.get('Content-Length'));
  if (Number.isFinite(declared) && declared > maxBytes) return null;
  if (!resp.body) return new Uint8Array(0);
  const reader = resp.body.getReader();
  const chunks = [];
  let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    total += value.byteLength;
    if (total > maxBytes) {
      await reader.cancel();
      return null;
    }
    chunks.push(value);
  }
  const out = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.byteLength;
  }
  return out;
}

function notFound() {
  return new Response('Not Found', {
    status: 404,
    headers: { 'Cache-Control': 'public, max-age=60' },
  });
}

export async function handleRequest(request, env, ctx, deps = {}) {
  const cache = deps.cache ?? globalThis.caches?.default;
  const fetcher = deps.fetcher ?? ((req, init) => fetch(req, init));
  const isHead = request.method === 'HEAD';

  if (
    request.headers.get('Upgrade')?.toLowerCase() === 'websocket' ||
    (request.method !== 'GET' && !isHead)
  ) {
    return fetcher(request);
  }

  const url = new URL(request.url);
  let decodedPath;
  try {
    decodedPath = decodeURIComponent(url.pathname);
  } catch {
    return new Response('Bad Request', { status: 400 });
  }
  if (url.pathname.includes('..') || decodedPath.includes('..')) {
    return new Response('Bad Request', { status: 400 });
  }

  const r2Eligible = isR2AssetPath(decodedPath);
  const fbEnabled =
    String(env.ENABLE_UPSTREAM_FALLBACK || '').toLowerCase() === 'true' &&
    Boolean(env.UPSTREAM_FALLBACK_URL);
  const fbEligible = fbEnabled && isFallbackAssetPath(decodedPath);

  if (!r2Eligible && !fbEligible) {
    return fetcher(request);
  }

  const cacheControl = env.CACHE_CONTROL || 'public, max-age=86400';
  const cacheKey = new Request(url.toString(), { method: 'GET' });

  if (cache) {
    const cached = await cache.match(cacheKey);
    if (cached) {
      return new Response(isHead ? null : cached.body, {
        status: cached.status,
        headers: cached.headers,
      });
    }
  }

  const key = decodedPath.replace(/^\/+/, '');

  if (r2Eligible && env.ASSETS_BUCKET) {
    const obj = isHead ? await env.ASSETS_BUCKET.head(key) : await env.ASSETS_BUCKET.get(key);
    if (obj) {
      const headers = new Headers();
      obj.writeHttpMetadata?.(headers);
      if (!headers.get('Content-Type')) headers.set('Content-Type', guessContentType(decodedPath));
      if (obj.httpEtag) headers.set('etag', obj.httpEtag);
      if (typeof obj.size === 'number') headers.set('Content-Length', String(obj.size));
      headers.set('Cache-Control', cacheControl);
      headers.set('X-Asset-Source', 'r2');
      if (isHead) return new Response(null, { status: 200, headers });
      const response = new Response(obj.body, { status: 200, headers });
      if (cache) ctx.waitUntil(cache.put(cacheKey, response.clone()));
      return response;
    }
  }

  if (fbEligible) {
    const maxBytes = Number(env.MAX_FALLBACK_BYTES) || DEFAULT_MAX_FALLBACK_BYTES;
    const upstreamUrl = `${env.UPSTREAM_FALLBACK_URL.replace(/\/+$/, '')}${decodedPath}`;
    let bytes = null;
    let upstreamType = '';
    try {
      const upResp = await fetcher(upstreamUrl, {
        method: 'GET',
        headers: { 'User-Agent': 'Mozilla/5.0 BB-r2-fallback' },
      });
      if (upResp.status === 200) {
        bytes = await readLimited(upResp, maxBytes);
        upstreamType = upResp.headers.get('Content-Type') || '';
      }
    } catch {
      bytes = null;
    }
    if (bytes) {
      const contentType = upstreamType || guessContentType(decodedPath);
      const headers = new Headers({
        'Content-Type': contentType,
        'Content-Length': String(bytes.byteLength),
        'Cache-Control': cacheControl,
        'X-Asset-Source': 'fallback',
      });
      if (env.ASSETS_BUCKET) {
        ctx.waitUntil(env.ASSETS_BUCKET.put(key, bytes, { httpMetadata: { contentType } }));
      }
      if (cache) {
        ctx.waitUntil(cache.put(cacheKey, new Response(bytes, { status: 200, headers })));
      }
      return new Response(isHead ? null : bytes, { status: 200, headers });
    }
  }

  if (decodedPath.toLowerCase().endsWith('.xml')) {
    return new Response(isHead ? null : EMPTY_XML, {
      status: 200,
      headers: {
        'Content-Type': 'application/xml; charset=utf-8',
        'Cache-Control': 'public, max-age=60',
      },
    });
  }
  const battleFallback = emptyBattleFallback(decodedPath, isHead);
  if (battleFallback) return battleFallback;
  return notFound();
}

export default {
  fetch(request, env, ctx) {
    return handleRequest(request, env, ctx);
  },
};
