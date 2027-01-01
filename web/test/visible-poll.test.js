import { test } from 'node:test';
import assert from 'node:assert/strict';
import { visiblePoll, superseded } from '../src/lib/poll.js';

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

// #481: Monitor restarts its refresh when another range is picked.
test('an answer or error for an earlier choice never replaces the new one', async (t) => {
	const doc = new EventTarget();
	doc.hidden = false;
	for (const late of ['resolve', 'reject']) {
		const live = Promise.withResolvers(), week = Promise.withResolvers();
		let shown = null, error = '';
		const load = (read) => async (signal) => {
			try { const v = await read; if (!superseded(signal)) shown = v; } catch (e) { if (!superseded(signal)) error = e.message; }
		};
		visiblePoll(load(live.promise), 60000, doc)(); // Live, then 7 days is picked
		t.after(visiblePoll(load(week.promise), 60000, doc));
		week.resolve('7d');
		await week.promise;
		live[late](late === 'resolve' ? 'live' : new Error('late'));
		await new Promise((r) => setTimeout(r, 5));
		assert.equal(shown, '7d');
		assert.equal(error, '');
	}
	assert.equal(superseded(AbortSignal.abort(new DOMException('', 'TimeoutError'))), false); // a time limit is shown
});
