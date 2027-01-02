import { test } from 'node:test';
import assert from 'node:assert/strict';
import { watchCopy } from '../src/lib/watchCopy.js';

const settle = () => new Promise((resolve) => setImmediate(resolve));

test('copy polling waits two seconds after each response and stops on completion', async (t) => {
	t.mock.timers.enable({ apis: ['setTimeout'] });
	const copy = { step: 'copying', job: { id: 42 } };
	const calls = [];
	const stop = watchCopy(copy, async (id, signal) => {
		calls.push(id);
		return { id, state: calls.length === 1 ? 'running' : 'done', signal };
	});
	await settle();
	assert.ok(copy.job.signal instanceof AbortSignal);
	t.mock.timers.tick(1999);
	assert.deepEqual(calls, [42]);
	t.mock.timers.tick(1);
	await settle();
	assert.equal(copy.step, 'done');
	t.mock.timers.tick(5000);
	assert.deepEqual(calls, [42, 42]);
	stop();
});

test('closing a copy ignores a late status response', async () => {
	const copy = { step: 'copying', job: { id: 42 } };
	const request = Promise.withResolvers();
	const stop = watchCopy(copy, () => request.promise);
	stop();
	request.resolve({ id: 42, state: 'done' });
	await settle();
	assert.equal(copy.step, 'copying');
	assert.deepEqual(copy.job, { id: 42 });
});
