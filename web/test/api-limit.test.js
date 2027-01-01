import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { api } from '../src/lib/api.js';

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
