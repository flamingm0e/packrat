import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sameBays, caseOf, drawingOf, casesFor, place, bayNumber, seenFrom, hasFeet, vendorsOf, toCheck } from '../src/lib/enclosure.js';

const slots = (n) => Array.from({ length: n }, (_, i) => ({ label: `Bay ${i + 1}`, disk: '' }));
const layout = (model, ...counts) => ({ name: 'x', ...(model ? { model } : {}), groups: counts.map((n) => ({ label: 'g', columns: 4, slots: slots(n) })) });
const rects = (n) => Array.from({ length: n }, (_, i) => ({ x: i * 10, y: 0, w: 8, h: 30 }));
const n5 = { id: 'jonsbo-n5', maker: 'Jonsbo', name: 'N5', enclosure: layout('jonsbo-n5', 8, 4, 4), drawing: { view: 'front', width: 355, height: 344, parts: [], bays: [rects(8), rects(4), []] } };
const n3 = { id: 'jonsbo-n3', maker: 'Jonsbo', name: 'N3', enclosure: layout('jonsbo-n3', 8, 1) };
const models = [n3, n5];

test('a layout is drawn as its case only while it has the case\'s bays', () => {
	assert.equal(drawingOf(layout('jonsbo-n5', 8, 4, 4), models), n5);
	assert.equal(drawingOf(layout('', 8, 4, 4), models), null, 'no model: a layout of one\'s own');
	assert.equal(drawingOf(layout('jonsbo-n5', 8, 4, 5), models), null, 'a bay more');
	assert.equal(drawingOf(layout('jonsbo-n5', 8, 4), models), null, 'a group fewer');
	assert.equal(drawingOf(layout('jonsbo-n3', 8, 1), models), null, 'a case without a drawing is a grid');
	assert.equal(drawingOf(layout('jonsbo-n9', 8, 4, 4), models), null, 'a case this version doesn\'t know');
	assert.equal(drawingOf(layout('jonsbo-n5', 8, 4, 4), []), null, 'the catalog hasn\'t loaded');
	assert.equal(drawingOf(null, models), null);
});

test('a drawing that lacks a bay is not used', () => {
	const short = { ...n5, drawing: { ...n5.drawing, bays: [rects(7), rects(4), []] } };
	assert.equal(drawingOf(layout('jonsbo-n5', 8, 4, 4), [short]), null);
	const none = { ...n5, drawing: { ...n5.drawing, bays: [[], [], []] } };
	assert.equal(drawingOf(layout('jonsbo-n5', 8, 4, 4), [none]), null);
});

test('the editor offers the cases a layout\'s bays match', () => {
	assert.deepEqual(casesFor(layout('', 8, 4, 4), models), [n5]);
	assert.deepEqual(casesFor(layout('', 8, 1), models), [n3]);
	assert.deepEqual(casesFor(layout('', 3), models), []);
	assert.equal(caseOf(layout('jonsbo-n3', 8, 1), models), n3);
	assert.equal(caseOf(layout('jonsbo-n3', 8, 2), models), null);
	assert.equal(sameBays({ groups: [] }, { groups: [] }), false);
});

test('bays are placed in percent of the case, and numbered by their labels', () => {
	assert.equal(place({ x: 0, y: 172, w: 355, h: 86 }, { width: 355, height: 344 }), 'left: 0%; top: 50%; width: 100%; height: 25%');
	assert.equal(bayNumber('Bay 12'), '12');
	assert.equal(bayNumber('SSD 1 '), 'SSD 1', 'not bay 1');
	assert.equal(bayNumber('bay 3'), '3');
	assert.equal(bayNumber('Top left'), 'Top left');
	assert.equal(bayNumber(''), '');
	assert.equal(seenFrom('front'), 'seen from the front');
	assert.equal(seenFrom('top'), 'seen from above');
});

// The 10-inch rack (owner, 2026-12-19)
import { rackBays, rackDraft, rackGroups, rackOnly } from '../src/lib/enclosure.js';

const kinds = [{ id: 'ssd4', units: 1, bays: 4 }, { id: 'vent', units: 1, bays: 0 }, { id: 'ssd10', units: 2, bays: 10, bay_counts: [10, 9, 6] }, { id: 'custom', units: 1, bays: 0, custom: true }];
const saved = {
	name: '10-inch rack, 3U',
	rack: { units: 3, modules: [{ kind: 'vent' }, { kind: 'ssd4' }, { kind: 'vent' }] },
	groups: [{ label: 'U2 · 4 × 2.5-inch hot-swap', columns: 4, slots: ['a', 'b', 'c', 'd'].map((d, i) => ({ label: `SSD ${i + 1}`, disk: `/dev/disk/by-id/${d}` })) }]
};

test('#383: editing a saved rack keeps every disk, or refuses until the modules are known', () => {
	const r = rackDraft(saved, kinds);
	assert.deepEqual(r.modules.map((m) => m.disks), [[], ['/dev/disk/by-id/a', '/dev/disk/by-id/b', '/dev/disk/by-id/c', '/dev/disk/by-id/d'], []]);
	assert.deepEqual(rackGroups(r, kinds, saved.groups).flatMap((g) => g.slots.map((s) => s.disk)), saved.groups[0].slots.map((s) => s.disk), 'saved again unchanged');
	assert.throws(() => rackDraft(saved, []), /aren't known yet/, 'the catalog hasn\'t loaded');
	assert.throws(() => rackDraft(saved, kinds.filter((k) => k.id !== 'ssd4')), /ssd4/, 'a module the catalog lacks');
});

test('#384: a rack with no bays has no groups, and adding a module with bays back works', () => {
	const r = { units: 2, modules: [{ key: 1, kind: 'vent', disks: [] }] };
	assert.deepEqual(rackGroups(r, kinds, []), []);
	assert.deepEqual(rackGroups(r, kinds, null), []);
	r.modules.push({ key: 2, kind: 'ssd4', disks: ['/dev/disk/by-id/a'] });
	const g = rackGroups(r, kinds, [{ label: 'U1', columns: 4, slots: [1, 2, 3, 4].map((n) => ({ label: `SSD ${n}`, disk: '' })) }]);
	assert.equal(g[0].slots[0].disk, '/dev/disk/by-id/a');
});

test('a rack as the API takes it: the builder\'s keys left out', () => {
	const r = rackOnly({ units: '2', modules: [{ key: 1, kind: 'ssd10', bays: '9', disks: ['x'] }, { key: 2, kind: 'custom', units: '1', groups: [{ bays: '3', size: '3.5', standing: false, rows: '1' }], disks: [] }] });
	assert.deepEqual(r, { units: 2, modules: [{ kind: 'ssd10', bays: 9 }, { kind: 'custom', units: 1, groups: [{ bays: 3, size: '3.5', rows: 1 }] }] });
	assert.equal(rackBays({ kind: 'ssd10', bays: 6 }, kinds), 6);
	assert.equal(rackBays({ kind: 'custom', groups: [{ bays: 2 }, { bays: '3' }] }, kinds), 5);
	assert.equal(rackBays({ kind: 'toaster' }, kinds), 0);
});

test('a 19-inch chassis has no feet; a case and a 10-inch rack do', () => {
	const d = (view, ...kinds) => ({ view, parts: kinds.map((kind) => ({ kind })) });
	assert.equal(hasFeet({ id: 'jonsbo-n5', drawing: d('front', 'vent') }), true);
	assert.equal(hasFeet({ id: 'supermicro-sc846', drawing: d('front', 'rail', 'rail') }), false);
	assert.equal(hasFeet({ name: 'my rack', drawing: d('front', 'rail', 'unit') }), true);
	assert.equal(hasFeet({ id: 'jonsbo-n1', drawing: d('top') }), false);
});

test('the vendors: each once, in name order whatever the case', () => {
	assert.deepEqual(vendorsOf([{ maker: 'UGREEN' }, { maker: 'Dell' }, { maker: 'inter' }, { maker: 'Dell' }]), ['Dell', 'inter', 'UGREEN']);
	assert.deepEqual(vendorsOf(null), []);
});

test('the bays to check: missing, watched and failing disks, not empty bays', () => {
	const enc = { groups: [{ slots: [{ disk: 'a' }, { disk: 'b' }, { disk: '' }] }, { slots: [{ disk: 'c' }, { disk: 'gone' }, { disk: 'd' }] }] };
	const byId = { a: { smart: { health: 'ok' } }, b: { smart: { health: 'watch' } }, c: { smart: { health: 'failing' } }, d: {} };
	assert.equal(toCheck(enc, byId), 3);
	assert.equal(toCheck(null, {}), 0);
});
