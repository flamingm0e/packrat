import { test } from 'node:test';
import assert from 'node:assert/strict';
import { defaults, toNas, fromNas, apps, app, appOf, appOfPath, sectionOf, migrate, lanesOf, placeLanes, laneOf } from '../src/lib/desktop/apps.js';

test('every alias names an app and one of its sections, and keeps an address', () => {
	for (const a of apps.filter((x) => x.alias)) {
		const [id, sec] = a.alias;
		assert.ok(app(id)?.sections?.some((s) => s.id === sec), `${a.id} → ${id}/${sec}`);
		assert.ok(a.href, a.id);
		assert.equal(appOf(a.id).id, id);
	}
	assert.equal(appOf('storage').id, 'storage');
	assert.equal(appOf('nope'), undefined);
});

test('a page belongs to the section whose address it is, else the longest one above it', () => {
	const storage = app('storage'), control = app('control'), monitor = app('monitor');
	assert.equal(sectionOf(storage, '/storage').id, 'pools');
	assert.equal(sectionOf(storage, '/storage/new').id, 'pools');
	assert.equal(sectionOf(storage, '/storage/disks').id, 'disks');
	assert.equal(sectionOf(storage, '/storage/disks/sda').id, 'disks');
	assert.equal(sectionOf(storage, '/storage/remotes?x=1').id, 'remotes');
	assert.equal(sectionOf(control, '/system').id, 'system');
	assert.equal(sectionOf(control, '/system?show=systems').id, 'systems');
	assert.equal(sectionOf(control, '/system?show=systems&link=1').id, 'systems');
	assert.equal(sectionOf(control, '/notifications?alert=7').id, 'notifications');
	assert.equal(sectionOf(monitor, '/').id, 'overview');
	assert.equal(sectionOf(monitor, '/jobs').id, 'jobs');
	assert.equal(sectionOf(monitor, '/files'), null);
	assert.equal(sectionOf(app('files'), '/files'), null);
});

test("a desktop of the first kind folds its pins and windows into today's apps, once", () => {
	const old = {
		home: 'dash',
		pinned: ['storage', 'files', 'shares', 'docker', 'backups', 'monitor', 'notifications', 'system'],
		windows: [
			{ id: 'a', app: 'shares' },
			{ id: 'b', app: 'network', path: '/network?tab=firewall' },
			{ id: 'c', app: 'storage' },
			{ id: 'd', app: 'web', url: 'https://one.example' },
			{ id: 'e', app: 'web', url: 'https://two.example' },
			{ id: 'f', app: 'system', sys: 'vault-deb' }
		]
	};
	const p = migrate(old);
	assert.deepEqual(p.pinned, ['storage', 'files', 'control', 'docker', 'backups', 'monitor']);
	assert.equal(p.home, 'both');
	// Shares and Network were both Control panel: one window stays, the first
	assert.deepEqual(p.windows.map((w) => w.id), ['a', 'c', 'd', 'e', 'f']);
	assert.deepEqual({ app: p.windows[0].app, sec: p.windows[0].sec, path: p.windows[0].path }, { app: 'control', sec: 'shares', path: '/shares' });
	assert.equal(p.windows[4].app, 'control');
	assert.deepEqual(migrate(p), p);
	assert.equal(migrate({ home: 'icons' }).home, 'icons');
});

test('the widget column deals a one-column desktop into two lanes, and keeps lanes once there are two', () => {
	const w = (id, x, y, wd = 12, h = 2) => ({ id, type: 'note', x, y, w: wd, h });
	// every widget full width, one under the other: left, right, left…
	const one = [w('a', 0, 0), w('b', 0, 2), w('c', 0, 4), w('d', 0, 6), w('e', 0, 8)];
	assert.deepEqual(lanesOf(one).map((l) => l.map((x) => x.id)), [['a', 'c', 'e'], ['b', 'd']]);
	const placed = placeLanes(lanesOf(one));
	assert.deepEqual(placed.map((x) => [x.id, x.x, x.y, x.w]), [['a', 0, 0, 6], ['c', 0, 2, 6], ['e', 0, 4, 6], ['b', 6, 0, 6], ['d', 6, 2, 6]]);
	// placed: the same lanes again, whatever order the list is in
	assert.deepEqual(lanesOf([...placed].reverse()).map((l) => l.map((x) => x.id)), [['a', 'c', 'e'], ['b', 'd']]);
	assert.deepEqual(placeLanes(lanesOf(placed)), placed);
	// a dashboard's grid: the right half of the grid is the right lane
	const grid = [w('h', 0, 0, 12), w('cpu', 0, 2, 3), w('mem', 3, 2, 3), w('net', 6, 2, 3), w('hot', 9, 2, 3)];
	assert.deepEqual(lanesOf(grid).map((l) => l.map((x) => x.id)), [['h', 'cpu', 'mem'], ['net', 'hot']]);
	assert.equal(laneOf({ x: 5 }), 0);
	assert.equal(laneOf({ x: 6 }), 1);
	assert.deepEqual(lanesOf([]), [[], []]);
});

test('New share, also with a folder filled in, is a screen of Control panel, not of Storage (#389)', () => {
	assert.equal(appOfPath('/shares/new?folder=%2Fmnt%2Ftank%2Fphotos').id, 'control');
	assert.equal(sectionOf(app('control'), '/shares/new?folder=%2Fmnt%2Ftank%2Fphotos').id, 'shares');
	assert.equal(appOfPath('/storage/subvolumes/tank').id, 'storage');
	assert.equal(appOfPath('/login'), null);
});

test('the enclosure follows the desktop independently of wallpaper and widgets', () => {
	const p = defaults();
	assert.equal(toNas(p).enclosure, undefined);
	assert.equal(fromNas(toNas(p)).showEnclosure, false);
	p.wallpaper = 'photo';
	p.showEnclosure = true;
	p.enclosureSize = 75;
	p.enclosureOpacity = 60;
	const saved = toNas(p);
	assert.deepEqual(saved.enclosure, { size: 75, opacity: 60 });
	assert.deepEqual(toNas(fromNas(saved)), saved);
	p.showEnclosure = false;
	assert.deepEqual(toNas(p), toNas({ ...defaults(), wallpaper: 'photo' }));
});
