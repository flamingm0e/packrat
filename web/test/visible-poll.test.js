import { test } from 'node:test';
import assert from 'node:assert/strict';
import { visiblePoll } from '../src/lib/poll.js';

test('hidden tabs stop polling and resume once on return', async () => {
	const doc = new EventTarget();
	function hide(hidden) {
		doc.hidden = hidden;
		doc.dispatchEvent(new Event('visibilitychange'));
	}
	hide(true);
	let calls = 0;
	const stop = visiblePoll(async () => { calls++; }, 60000, doc);
	assert.equal(calls, 0);
	hide(false);
	assert.equal(calls, 1);
	hide(true);
	hide(false); // still waiting for the first request
	assert.equal(calls, 1);
	await Promise.resolve();
	hide(true);
	hide(false);
	assert.equal(calls, 2);
	stop();
	hide(false);
	assert.equal(calls, 2);
});

test('a refresh that is never answered is canceled, and tried again', async () => {
	const doc = new EventTarget();
	doc.hidden = false;
	let calls = 0;
	const stop = visiblePoll((signal) => {
		calls++;
		return calls > 1 ? undefined : new Promise((done) => signal.addEventListener('abort', done));
	}, 20, doc, 30);
	await new Promise((r) => setTimeout(r, 150));
	stop();
	assert.ok(calls > 1, `${calls} calls`);
});
