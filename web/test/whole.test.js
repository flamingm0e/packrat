import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mtuOf, vlanID, whole } from '../src/lib/whole.js';

test('a whole number, all of it, or nothing (#444)', () => {
	assert.equal(whole(' 1500 '), 1500);
	for (const s of ['20.5', '1500x', '-1', '1e3', '0x10', '', ' ', null, undefined]) assert.equal(whole(s), null, `${s}`);
});

test('VLAN IDs and MTUs', () => {
	assert.equal(vlanID('20'), 20);
	assert.equal(vlanID('020'), 20);
	for (const s of ['20.5', '20abc', '0', '4095', '']) assert.equal(vlanID(s), null, s);
	assert.equal(mtuOf(''), 0);
	assert.equal(mtuOf('  '), 0);
	assert.equal(mtuOf('9000'), 9000);
	for (const s of ['1500.5', 'abc', '15OO', '0']) assert.equal(mtuOf(s), -1, s);
});
