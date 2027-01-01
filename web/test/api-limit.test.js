import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { api } from '../src/lib/api.js';
import { widgetReads, railReads } from '../src/lib/desktop/reads.js';
import { inTurn, poll } from '../src/lib/poll.js';

test('a read past its time limit fails, also part way through the answer', async (t) => {
	const real = globalThis.fetch;
	let part = false;
	const srv = createServer((q, r) => { if (part) { r.writeHead(200, { 'content-type': 'application/json' }); r.write('{"hostname":'); } });
	await new Promise((r) => srv.listen(0, '127.0.0.1', r));
	globalThis.fetch = (p, o) => real(`http://127.0.0.1:${srv.address().port}${p}`, o);
	t.after(() => { globalThis.fetch = real; srv.closeAllConnections(); srv.close(); });
	await assert.rejects(api.status(AbortSignal.timeout(50)), /No answer in time/);
	part = true;
	await assert.rejects(api.status(AbortSignal.timeout(200)), /No answer in time/);
});

// #480: a fake fetch that never answers the paths in stuck, until canceled.
function stall(t, stuck) {
	const real = globalThis.fetch, asked = [];
	globalThis.fetch = (p, { signal } = {}) => {
		asked.push(p);
		if (!stuck(p)) return Promise.resolve(new Response('{}'));
		return new Promise((_, no) => signal?.addEventListener('abort', () => no(signal.reason)));
	};
	t.after(() => { globalThis.fetch = real; });
	return asked;
}

test('every widget read ends at its time limit, and the others still come', { timeout: 5000 }, async (t) => {
	stall(t, () => true);
	await Promise.all(Object.entries(widgetReads).map(([k, read]) => assert.rejects(read(AbortSignal.timeout(30)), /No answer in time/, k)));
	stall(t, (p) => p === '/api/v1/pools');
	const got = [];
	await inTurn(['pools', 'status', 'net'], async (k, signal) => { try { await widgetReads[k](signal); got.push(k); } catch { /* kept as it was */ } }, { limit: 30 });
	assert.deepEqual(got, ['status', 'net']);
});

test('the rail reads again after a request that was never answered', { timeout: 5000 }, async (t) => {
	let down = true, good = 0;
	stall(t, () => down);
	const stop = poll(async (signal) => {
		const [m, n] = await railReads(signal);
		if (m && n) good++;
		down = false;
	}, () => 10, () => false, 30);
	await new Promise((r) => setTimeout(r, 200));
	stop();
	assert.ok(good > 0);
});
