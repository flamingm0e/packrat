import { test } from 'node:test';
import assert from 'node:assert/strict';
import { LEAD, endsAtOnce, logRows } from '../src/lib/alertlog.js';

const l = (n, program = 'kernel') => ({ time: `t${n}`, service: 'kernel', program, message: `m${n}` });

test('the lines, with the gap after the first two', () => {
	const log = { lines: [1, 2, 12, 13, 14].map((n) => l(n)), dropped: 9 };
	assert.deepEqual(logRows(log, (t) => t), ['t1 kernel: m1', 't2 kernel: m2', '   … 9 more', 't12 kernel: m12', 't13 kernel: m13', 't14 kernel: m14']);
	assert.deepEqual(logRows({ lines: [l(1, '')] }, (t) => t), ['t1 kernel: m1']);
	assert.deepEqual(logRows({ hidden: true }, (t) => t), []);
});

test('dismissing ends all but a failed service', () => {
	assert.ok(endsAtOnce({ event: 'log_disk', log: {} }));
	assert.ok(!endsAtOnce({ event: 'log_service', log: {} }));
	assert.ok(!endsAtOnce({ event: 'pool_degraded' }));
	assert.equal(Object.keys(LEAD).length, 4);
});
