import { test } from 'node:test';
import assert from 'node:assert/strict';
import { available, destination, matchesCopy, menuActions, pathOf, preferences, previewable, rangeTicks, still, takes, touches, closeText, copyName, dropped, openText, viewKind } from '../src/routes/files/workspace.js';

const targets = [{ id: 'Photos' }, { id: 'pool/Backup' }];
const folder = { share: 'Photos', dir: '2026' };

test('Files remembers the layout and favorites, and ignores what is not one', () => {
	const saved = JSON.stringify({ split: true, hidden: false, pins: [folder, null, { share: 'Photos' }, { dir: 'x' }] });
	assert.deepEqual(preferences(saved), { split: true, hidden: false, pins: [folder] });
	for (const raw of [null, 'broken', '{"pins":1,"split":"false"}']) {
		assert.deepEqual(preferences(raw), { split: false, hidden: false, pins: [] });
	}
});

test('a favorite on a disk that is away is hidden, and saving keeps it', () => {
	const away = { share: 'disk/travel', dir: 'maps' };
	const prefs = preferences(JSON.stringify({ split: false, hidden: false, pins: [away, folder] }));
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
	// what a browser can show opens (owner, 2027-01-02)
	assert.deepEqual(menuActions([file], { readOnly: true, canView: true }), ['view', 'details', 'download']);
	assert.deepEqual(menuActions([dir], { readOnly: true, canView: false }), ['open', 'zip']);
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

test('what opens in the page, and what only downloads', () => {
	const kind = (name, size = 10) => viewKind({ name, size });
	assert.deepEqual(['a.JPG', 'x.svg', 'p.pdf', 's.flac', 'm.mkv', 'compose.yaml', 'page.html', 'Dockerfile', '.env', 'README'].map((n) => kind(n)),
		['image', 'image', 'pdf', 'audio', 'video', 'text', 'text', 'text', 'text', 'text']);
	assert.deepEqual(['a.zip', 'b.docx', 'c.iso', 'd.sqlite', 'two.dots.bin'].map((n) => kind(n)), ['', '', '', '', '']);
	assert.equal(kind('big.log', 3 << 20), '');
	assert.equal(kind('film.mp4', 9e9), 'video');
	assert.equal(viewKind({ name: 'photos.jpg', dir: true }), '');
});

test('a text file keeps its line endings and byte order mark', () => {
	for (const raw of ['a\nb\n', 'a\r\nb\r\n', 'a\rb', '\uFEFFa\r\nb', '', 'one line']) {
		const f = openText(raw);
		assert.equal(f.mixed, false);
		assert.ok(!f.text.includes('\r') && !f.text.includes('\uFEFF'));
		assert.equal(closeText(f.text, f), raw);
	}
	const f = openText('a\r\nb\r\nc\nd');
	assert.equal(f.mixed, true);
	assert.equal(closeText(f.text, f), 'a\r\nb\r\nc\r\nd');
});

test('a copy is named beside the file', () => {
	assert.deepEqual([copyName('app.yaml'), copyName('app.yaml', 2), copyName('.env'), copyName('README')], ['app (copy).yaml', 'app (copy 2).yaml', '.env (copy)', 'README (copy)']);
});

test('a dropped folder comes with everything in it', async () => {
	const file = (name) => ({ isFile: true, name, file: (ok) => ok({ name, size: 1 }) });
	const dir = (name, ...groups) => ({ name, createReader: () => ({ readEntries: (ok) => ok(groups.shift() ?? []) }) });
	const bad = { isFile: true, name: 'locked', file: (_, no) => no(new Error('no')) };
	const items = [dir('Trip', [file('a'), dir('empty')], [file('b'), bad]), file('c')].map((e) => ({ kind: 'file', webkitGetAsEntry: () => e }));
	const got = await dropped({ items: [...items, { kind: 'string' }], files: [] });
	assert.deepEqual(got.files.map((f) => f.path), ['Trip/a', 'Trip/b', 'c']);
	assert.deepEqual(got.dirs, ['Trip', 'Trip/empty']);
	assert.deepEqual(got.failed, ['Trip/locked']);
	assert.deepEqual((await dropped({ items: [], files: [{ name: 'x' }] })).files[0].path, 'x');
});

test('items dragged to the other pane', () => {
	const drag = { from: 1, folder: '/tank/photos', paths: ['/tank/photos/a', '/tank/photos/b.jpg'] };
	assert.ok(takes(drag, 2, '/tank/team'));
	assert.ok(takes(drag, 2, '/tank/photos/ab')); // only begins like an item
	assert.ok(!takes(drag, 1, '/tank/team')); // the pane they're from
	assert.ok(!takes(drag, 2, '/tank/photos')); // they're there
	assert.ok(!takes(drag, 2, '/tank/photos/a'));
	assert.ok(!takes(drag, 2, '/tank/photos/a/in'));
	assert.ok(!takes(null, 2, '/tank/team'));
});

test('a copy\'s review is never taken for a move', () => {
	const picker = { place: 'a', to: 'b', sub: '', paths: ['x'] }, plan = { place: 'a', to_place: 'b', to: '', paths: ['x'] };
	assert.ok(matchesCopy(plan, picker));
	assert.ok(!matchesCopy(plan, { ...picker, move: true }));
	assert.ok(matchesCopy({ ...plan, move: true }, { ...picker, move: true }));
});
