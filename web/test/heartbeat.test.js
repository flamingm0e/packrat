import test from 'node:test';
import assert from 'node:assert/strict';
import { beatRow, beatState } from '../src/lib/heartbeat.js';

const hm = (t) => t.slice(11, 16);
const ok = { at: '2026-12-28T14:30:04Z', ok: true, status: 200, ms: 180 };
const bad = { at: '2026-12-28T14:30:14Z', ok: false, ms: 20000, error: 'the connection timed out' };

test('the heartbeat in the list', () => {
	assert.equal(beatState(undefined), 'off');
	assert.deepEqual(beatRow({ on: false }, hm), { line: 'Off', st: ['Off', 'idle'] });
	assert.equal(beatRow({ on: true }, hm).line, 'First call within a minute');
	assert.deepEqual(beatRow({ on: true, last: ok, answered: ok.at }, hm), { line: 'Last call 14:30 · answered', st: ['On', 'ok'] });
	assert.deepEqual(beatRow({ on: true, last: bad, failing: '2026-12-28T13:55:04Z' }, hm), { line: 'No answer since 13:55', st: ['No answer', 'warn'] });
	// a check that hangs matters more than how the last call went
	assert.equal(beatRow({ on: true, last: ok, stalled: true }, hm).st[1], 'warn');
});
