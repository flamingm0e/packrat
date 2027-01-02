import { test } from 'node:test';
import assert from 'node:assert/strict';
import { watchJob } from '../src/lib/watchJob.js';

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

test('a job is followed past a failed read, until it ends', async () => {
	const answers = [{ state: 'waiting' }, null, { state: 'running' }, { state: 'done' }, { state: 'never' }], seen = [];
	let reads = 0;
	watchJob(7, async (id) => { assert.equal(id, 7); const a = answers[reads++]; if (!a) throw new Error('no answer'); return a; }, (j) => seen.push(j.state), 1);
	await sleep(80);
	assert.deepEqual(seen, ['waiting', 'running', 'done']);
	assert.equal(reads, 4);
});

test('leaving the page stops it, also while an answer is on its way (#494)', async () => {
	const gate = Promise.withResolvers(), seen = [];
	let reads = 0;
	const stop = watchJob(1, async () => { reads++; await gate.promise; return { state: 'running' }; }, (j) => seen.push(j), 1);
	stop();
	gate.resolve();
	await sleep(30);
	assert.equal(reads, 1);
	assert.deepEqual(seen, []);
});

test('a hidden tab asks for nothing', async () => {
	globalThis.document = { hidden: true };
	let reads = 0;
	const stop = watchJob(1, async () => { reads++; return { state: 'running' }; }, () => {}, 1);
	await sleep(30);
	stop();
	delete globalThis.document;
	assert.equal(reads, 0);
});
