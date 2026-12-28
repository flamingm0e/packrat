import { test } from 'node:test';
import assert from 'node:assert/strict';
import { choice, setting, flag, since, poolLine, nowLabel, asleepNames, expect, whyNot, LENGTHS } from '../src/lib/spindown.js';
import { smartState } from '../src/lib/format.js';

test('spin-down: times, the pool’s row, the button', () => {
	assert.deepEqual([0, 10, 60, 120].map(choice), ['Never', 'After 10 min', 'After 1 hour', 'After 2 hours']);
	assert.deepEqual([0, 20].map(setting), ['Never', 'After 20 min idle']);
	assert.deepEqual([0, 30, 60, 120].map(flag), ['never', '30m', '1h', '2h']);
	const p = { can: true, after_minutes: 20, asleep: 5, disks: ['a', 'b', 'c', 'd', 'e', 'f'] };
	assert.equal(poolLine(p), 'After 20 min idle · 5 of 6 asleep');
	assert.equal(poolLine({ ...p, wakes: 11 }), 'After 20 min idle · 5 of 6 asleep · woken 11 times in the last 24 hours');
	assert.match(poolLine({ ...p, wakes: 1 }), /woken once in/);
	assert.equal(poolLine({ ...p, after_minutes: 0, asleep: 0 }), 'Never');
	assert.equal(poolLine({ ...p, after_minutes: 0, asleep: 1 }), 'Never · 1 of 6 asleep');
	assert.equal(poolLine({ can: false, reason: 'it has no spinning disks', disks: [] }), 'Not available: it has no spinning disks.');
	assert.equal(nowLabel({ pool: 'vault', together: ['sdi', 'sdj'] }), 'Spin down vault (2 disks)');
	assert.equal(nowLabel({ pool: 'media' }), 'Spin down now');
	assert.deepEqual(asleepNames({ disks: [{ name: 'sda', power: 'awake' }, { name: 'sdb', power: 'asleep' }] }), ['sdb']);
	assert.match(expect({}, '03:00')[2], /03:00/);
	assert.equal(since(0, 25 * 60000), '25 min ago');
});

test('a sleeping disk keeps its health in view', () => {
	assert.equal(smartState({ standby: true, health: 'ok' }).label, 'Asleep');
	assert.deepEqual(smartState({ standby: true, health: 'watch' }), { label: 'Asleep · watch', cls: 'warn' });
});

test('the box for a new pool: which disks can', () => {
	const view = { disks: [{ name: 'sda', can: false, reason: 'it’s solid-state' }, { name: 'sdb', can: true }] };
	assert.equal(whyNot(view, ['sda', 'sdb']), '');
	assert.match(whyNot(view, ['sda']), /sda can’t be spun down: it’s solid-state/);
	assert.match(whyNot({ ...view, other: { name: 'hd-idle', fix: 'systemctl disable --now hd-idle' } }, ['sdb']), /hd-idle already/);
	assert.equal(whyNot(null, ['sda']), '');
	assert.deepEqual([20, 60, 120].map(LENGTHS), ['20 minutes', '1 hour', '2 hours']);
});
