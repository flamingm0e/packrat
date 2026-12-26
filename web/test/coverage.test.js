import { test } from 'node:test';
import assert from 'node:assert/strict';
import { SHOW, keepSizes, preset } from '../src/lib/coverage.js';

test('the lists', () => {
	const items = [{ state: 'bad', offsite: 0 }, { state: 'late', offsite: 1 }, { state: 'ok', offsite: 0 }, { state: 'ok', offsite: 1 }, { state: 'skip', offsite: 0 }];
	assert.deepEqual(SHOW.map(([k, , f]) => [k, items.filter(f).length]), [['all', 5], ['look', 2], ['none', 2], ['skip', 1]]);
});

test('sizes stay until they are measured again', () => {
	const v = keepSizes({ items: [{ id: 'a' }, { id: 'b', bytes: 2 }, { id: 'c' }] }, { items: [{ id: 'a', bytes: 1, partial: true }, { id: 'b', bytes: 1 }] });
	assert.deepEqual(v.items, [{ id: 'a', bytes: 1, partial: true }, { id: 'b', bytes: 2 }, { id: 'c' }]);
	assert.deepEqual(keepSizes({ items: [{ id: 'a' }] }, null).items, [{ id: 'a' }]);
});

test('what Back it up fills in', () => {
	assert.deepEqual(preset({ kind: 'share', name: 'x', folders: ['/a'] }), { sources: ['/a'], stacks: [] });
	assert.deepEqual(preset({ kind: 'stack', name: 'x', folders: [] }), { sources: [], stacks: [{ name: 'x', folders: [], left_out: [], stop: false }] });
	assert.equal(preset({ kind: 'volume', name: 'tank/vm', folders: [] }), null);
});
