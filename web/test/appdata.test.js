import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { about, note, pick, picked, sources, total } from '../src/lib/appdata.js';

const media = { id: '/mnt/media', in: false, why: 'used by 3 stacks', bytes: 1024 ** 4 };
const dir = { id: '/tank/apps/x', in: true, why: 'compose folder', bytes: 2 * 1024 ** 3 };
const vol = { id: 'pgdata', in: true, why: 'Docker volume', live: 'it’s on the system disk' };

test('what a plan takes of a stack', () => {
	let c = { folders: [], left_out: [] };
	assert.equal(picked(c, dir), true);
	assert.equal(picked(c, media), false);
	c = pick(pick(c, media, true), dir, false);
	assert.deepEqual(c, { folders: ['/mnt/media'], left_out: ['/tank/apps/x'] });
	assert.equal(picked(c, dir), false);
	assert.deepEqual(pick(c, dir, true).left_out, []);
	assert.equal(about(dir), 'compose folder · 2.0 GiB');
	assert.equal(about(vol), 'Docker volume');
	assert.equal(total([dir, vol]), 'over 2.0 GiB');
	assert.equal(total([vol]), '');
	assert.equal(sources({ sources: ['/a'], stacks: [{ name: 'x' }] }), '/a, stack x');
});

test('the notes are the ones the server has', () => {
	const go = readFileSync(new URL('../../internal/appdata/appdata.go', import.meta.url), 'utf8');
	for (const [db, stop, parts] of [[false, false, [dir]], [true, false, [dir]], [true, true, [dir]]]) {
		assert.ok(go.includes(`"${note({ database: db }, parts, stop).text}"`));
	}
	for (const bit of ['It’s down until its files are backed up, because ', 'Then it starts again, also if the backup fails.', ' can’t be in a snapshot (', '), so it’s read while it changes', ': its database may not be usable from this copy.']) {
		assert.ok(go.includes(bit), bit);
		assert.ok([note({ database: true }, [dir, vol], false), note({}, [dir, vol], true)].some((n) => n.text.includes(bit)), bit);
	}
	assert.equal(note({ database: true }, [dir, vol], false).warn, true);
	assert.equal(note({}, [dir, vol], false).warn, false);
});
