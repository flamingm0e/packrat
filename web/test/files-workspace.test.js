import { test } from 'node:test';
import assert from 'node:assert/strict';
import { available, destination, matchesCopy, menuActions, pathOf, preferences, previewable, rangeTicks, still, touches } from '../src/routes/files/workspace.js';

const targets = [{ id: 'Photos' }, { id: 'pool/Backup' }];
const folder = { share: 'Photos', dir: '2026' };

test('Files remembers the layout and favorites, and ignores what is not one', () => {
	const saved = JSON.stringify({ split: true, pins: [folder, null, { share: 'Photos' }, { dir: 'x' }] });
	assert.deepEqual(preferences(saved), { split: true, pins: [folder] });
	for (const raw of [null, 'broken', '{"pins":1,"split":"false"}']) {
		assert.deepEqual(preferences(raw), { split: false, pins: [] });
	}
});

test('a favorite on a disk that is away is hidden, and saving keeps it', () => {
	const away = { share: 'disk/travel', dir: 'maps' };
	const prefs = preferences(JSON.stringify({ split: false, pins: [away, folder] }));
	assert.deepEqual(available(prefs.pins, targets), [folder]);
	prefs.split = true; // as Split view does, then saves
	const again = preferences(JSON.stringify(prefs));
	assert.deepEqual(available(again.pins, [...targets, { id: 'disk/travel' }]), [away, folder]);
});

test('a change is shown in the other tabs on that folder, above it and inside it', () => {
	const share = { root: '/tank/photos' }, pool = { root: '/tank/' }, remote = { root: 'cloud:' };
	const changed = [pathOf(share, '2026'), pathOf(share, 'Archive')]; // a move between the two
	for (const open of [pathOf(share, '2026'), pathOf(pool, 'photos/Archive'), pathOf(share, ''), pathOf(pool, ''), pathOf(share, '2026/Trip')]) {
		assert.equal(touches(open, changed), true, open);
	}
	for (const open of [pathOf(share, '2025'), pathOf(share, '2026 old'), pathOf(pool, 'docs'), pathOf(remote, '2026'), null]) {
		assert.equal(touches(open, changed), false, String(open));
	}
	assert.equal(touches(pathOf(remote, ''), [pathOf(remote, 'docs')]), true);
});

test('a ticked item that is gone from the list is no longer selected', () => {
	assert.deepEqual(still(new Set(['a', 'gone']), [{ name: 'a' }, { name: 'b' }, { name: 'c' }]), new Set(['a']));
	assert.deepEqual(still(new Set(['a']), []), new Set());
});

test('Copy to can suggest a different folder in the same share or a writable pool', () => {
	assert.equal(destination(folder, targets, 'Photos', ''), folder);
	const archive = { share: 'pool/Backup', dir: 'Archive' };
	assert.equal(destination(archive, targets, 'Photos', '2026'), archive);
});

test('Copy to ignores identical, unavailable and disallowed destinations', () => {
	assert.equal(destination(folder, targets, 'Photos', '2026'), null);
	for (const other of [null, { ...folder, unavailable: true }, { share: 'remote:other', dir: '' }]) {
		assert.equal(destination(other, targets, 'Photos', ''), null);
	}
});

test('only bounded raster images get previews, with a smaller budget in lists', () => {
	const photo = { name: 'summer.JPG', size: 1024 * 1024 };
	assert.equal(previewable(photo, 'list'), false);
	assert.equal(previewable(photo, 'grid'), true);
	for (const props of [{ dir: true }, { name: 'notes.svg' }, { size: 0 }, { size: 13 * 1024 * 1024 }]) {
		assert.equal(previewable({ ...photo, ...props }, 'grid'), false);
	}
});

test('the right-click menu offers only what can be done there', () => {
	const file = { name: 'a.txt' }, dir = { name: 'docs', dir: true };
	const admin = { readOnly: false, canCopy: true, canRestore: false, isBackup: false };
	assert.deepEqual(menuActions([file], admin), ['details', 'download', null, 'copy', 'move', 'rename', null, 'delete']);
	assert.deepEqual(menuActions([dir], { ...admin, canCopy: false }), ['open', 'zip', null, 'move', 'rename', null, 'delete']);
	assert.deepEqual(menuActions([file, dir], admin), ['zip', null, 'copy', 'move', null, 'delete']);
	assert.deepEqual(menuActions([], admin), ['mkdir', 'upload', 'uploadFolder', null, 'selectAll', 'refresh']);
	// read-only: look and download; a disk mounted read-only can still be copied off
	const ro = { ...admin, readOnly: true };
	assert.deepEqual(menuActions([file], { ...ro, canCopy: false }), ['details', 'download']);
	assert.deepEqual(menuActions([file], ro), ['details', 'download', null, 'copy']);
	assert.deepEqual(menuActions([], ro), ['selectAll', 'refresh']);
	// a snapshot, and a backup, which downloads one item at a time
	const old = { readOnly: true, canCopy: false, canRestore: true, isBackup: false };
	assert.deepEqual(menuActions([file, dir], old), ['zip', null, 'restore']);
	assert.deepEqual(menuActions([file, dir], { ...old, isBackup: true }), ['restore']);
});

test('filenames inherited from Object are selected only by explicit ticks', () => {
	const names = ['constructor', 'toString', '__proto__', 'hasOwnProperty'];
	const entries = names.map((name) => ({ name }));
	assert.equal(still(new Set(), entries).size, 0);
	for (const name of names) {
		const ticked = rangeTicks(names, new Set(), name, name);
		assert.deepEqual([...still(ticked, entries)], [name]);
	}
});

test('resizing and reversing Shift+click keeps independent ticks under the old range', () => {
	const names = ['a', 'b', 'c', 'd', 'e', 'f'];
	const baseline = new Set(['d', 'b']);
	const select = (to) => rangeTicks(names, baseline, 'b', to);
	assert.deepEqual(select('e'), new Set('bcde'));
	assert.deepEqual(select('c'), new Set('bcd'));
	assert.deepEqual(select('a'), new Set('abd'));
	assert.deepEqual(select('b'), new Set('bd'));
	assert.deepEqual(baseline, new Set('bd'));
	assert.deepEqual(rangeTicks(names, new Set(), 'gone', 'd'), new Set('d'));
});

test('a delayed review must match the current source, paths and destination', () => {
	const picker = { place: 'Photos', paths: ['a', 'b'], to: 'Backup', sub: 'Archive' };
	const plan = { place: 'Photos', paths: ['a', 'b'], to_place: 'Backup', to: 'Archive' };
	assert.equal(matchesCopy(plan, picker), true);
	for (const change of [{ place: 'Other' }, { paths: ['a'] }, { paths: ['a', 'c'] }, { to: 'remote:cloud' }, { sub: '' }]) {
		assert.equal(matchesCopy(plan, { ...picker, ...change }), false);
	}
});
