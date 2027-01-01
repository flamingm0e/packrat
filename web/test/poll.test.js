import { test } from 'node:test';
import assert from 'node:assert/strict';
import { poll, inTurn } from '../src/lib/poll.js';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

test('inTurn runs everything once, never more than its lanes at a time', async () => {
	let now = 0, most = 0;
	const done = [];
	const run = async (k) => { most = Math.max(most, ++now); await sleep(5); now--; done.push(k); };
	await inTurn([1, 2, 3, 4, 5], run, { lanes: 2 });
	assert.deepEqual(done.sort(), [1, 2, 3, 4, 5]);
	assert.equal(most, 2);
	most = 0;
	await inTurn([1, 2, 3], run);
	assert.equal(most, 1);
	await inTurn([], run);
});

test('inTurn skips what is left once it is stopped', async () => {
	const done = [];
	await inTurn([1, 2, 3], async (k) => done.push(k), { stop: () => done.length >= 1 });
	assert.deepEqual(done, [1]);
});

test('poll fetches nothing while paused, and carries on after', async () => {
	let paused = true, n = 0;
	const stop = poll(async () => { n++; }, () => 60000, () => paused);
	await sleep(50);
	assert.equal(n, 0);
	paused = false;
	await sleep(1100);
	assert.equal(n, 1);
	stop();
});

test('a slow refresh cannot overlap the next poll or restart after cleanup', async () => {
	const gate = Promise.withResolvers();
	let runs = 0;
	const stop = poll(async () => { runs++; await gate.promise; }, () => 1);
	await sleep(20);
	assert.equal(runs, 1);
	stop();
	gate.resolve();
	await sleep(20);
	assert.equal(runs, 1);
});

test('poll cancels a run that is never answered, and runs again', async () => {
	let runs = 0;
	const stop = poll((signal) => {
		runs++;
		return runs > 1 ? undefined : new Promise((done) => signal.addEventListener('abort', done));
	}, () => 20, () => false, 30);
	await sleep(150);
	stop();
	assert.ok(runs > 1, `${runs} runs`);
});
