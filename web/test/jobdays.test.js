import { test } from 'node:test';
import assert from 'node:assert/strict';
import { byDay } from '../src/lib/jobdays.js';

test('a job that ran past midnight does not list a day twice', () => {
	// newest finished first, as packratd sends them
	const jobs = [
		{ id: 4, started: null, due: '2026-12-26T00:15:00Z' }, // skipped: never started
		{ id: 3, started: '2026-12-26T00:10:00Z' },
		{ id: 2, started: '2026-12-25T23:00:00Z' }, // finished 00:08
		{ id: 1, started: '2026-12-26T00:01:00Z' }
	];
	const days = byDay(jobs, (t) => t.slice(0, 10));
	assert.deepEqual(days.map((d) => [d.label, d.items.map((j) => j.id)]), [['2026-12-26', [4, 3, 1]], ['2026-12-25', [2]]]);
	assert.deepEqual(jobs.map((j) => j.id), [4, 3, 2, 1]);
});
