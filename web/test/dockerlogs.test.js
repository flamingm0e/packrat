import test from 'node:test';
import assert from 'node:assert/strict';
import { around, fromURL, gaps, liveQuery, logName, logsHref, mark, merge, oldest, picked, pieces, rowOf, shorten, toCommand, toQuery, trim, when } from '../src/lib/dockerlogs.js';

const F = { of: ['photos'], level: 'all', time: 'latest', since: '', until: '', search: '', line: '' };

test('the address keeps what is picked and the filters', () => {
	assert.equal(logsHref(F), '/docker/logs?of=photos');
	assert.equal(logsHref({ of: ['photos/server'] }), '/docker/logs?of=photos%2Fserver');
	for (const f of [F, { ...F, of: ['a/b', 'c'], level: 'error', time: '1h', search: 'x y' }, { ...F, time: 'range', since: '2026-12-28T10:00', until: '2026-12-28T11:00', line: 'a/b@1.0' }, { ...F, of: [] }])
		assert.deepEqual(fromURL(new URL(logsHref(f), 'http://x').searchParams), f);
	assert.deepEqual(fromURL(new URLSearchParams('of=a&of=a&of=&level=loud&time=never')), { ...F, of: ['a'] });
});

test('what the API is asked', () => {
	const now = Date.parse('2026-12-28T12:00:00Z');
	assert.deepEqual(toQuery(F, now), { of: ['photos'] });
	assert.deepEqual(toQuery({ ...F, level: 'error', time: '1h', search: ' x ' }, now), { of: ['photos'], level: 'error', search: 'x', since: '2026-12-28T11:00:00.000Z' });
	assert.equal(toQuery({ ...F, time: 'start' }, now).since, 'start');
	assert.deepEqual(toQuery({ ...F, time: 'range', since: 'a' }, now), { of: ['photos'], since: 'a' });
});

test('the command', () => {
	const c = (o, follow) => toCommand({ ...F, ...o }, follow);
	assert.equal(c({}, true), 'pkr stack logs photos --follow');
	assert.equal(c({ of: ['photos/server'] }), 'pkr stack logs photos server');
	assert.equal(c({ of: ['photos/server', 'photos/redis'] }), 'pkr stack logs photos server redis');
	assert.equal(c({ of: ['photos', 'media/jellyfin'] }), 'pkr stack logs photos/ media/jellyfin');
	assert.equal(c({ level: 'error', time: 'start', search: "it's" }), `pkr stack logs photos --level error --since start --search='it'\\''s'`);
	assert.equal(c({ of: [] }), 'pkr stack logs');
});

const S = [{ name: 'photos', containers: [{ log_name: 'server', service: 'server' }, { log_name: 'web-1', service: 'web' }, { log_name: 'web-2', service: 'web' }] }, { name: 'tools', containers: [{ log_name: 'pdf', service: 'pdf' }] }];
test('picking', () => {
	assert.deepEqual(picked(['tools', 'photos/web'], S), ['photos/web-1', 'photos/web-2', 'tools/pdf']);
	assert.deepEqual(picked(['photos', 'gone/x'], S), ['photos/server', 'photos/web-1', 'photos/web-2']);
	assert.deepEqual(shorten(['photos/web-2', 'photos/server', 'photos/web-1', 'tools/pdf'], S), ['photos', 'tools/pdf']);
	assert.deepEqual(shorten(['photos/web-2', 'gone/x'], S), ['photos/web-2']);
});

const L = (id, time, of = 'a/b') => ({ id, time, of });
test('lines put together', () => {
	const a = [L('1', '2026-12-28T10:00:00.1Z'), L('3', '2026-12-28T10:00:00.1000002Z')];
	assert.deepEqual(merge(a, [L('2', '2026-12-28T10:00:00.1000001Z', 'c/d'), a[1]]).map((l) => l.id), ['1', '2', '3']);
	assert.equal(merge(a, [a[0]]), a);
	assert.deepEqual(merge([], [a[0], a[0], a[1]]).map((l) => l.id), [a[0].id, a[1].id]);
	assert.deepEqual(trim([L('1', '', 'x'), L('2', '', 'y'), L('3', '', 'y')], 2), { lines: [L('2', '', 'y'), L('3', '', 'y')], lost: ['x'] });
	const ls = [L('1', '', 'x'), L('2', '', 'y'), L('3', '', 'z'), L('4', '', 'y')];
	assert.deepEqual(gaps(ls, { x: true, y: true }), { 2: 'y' });
	assert.deepEqual(oldest(ls, ['y', 'none', 'z']), ['2', '3']);
});

test('colors', () => {
	assert.deepEqual(pieces('a\x1b[1;31mb\x1b[0mc'), [{ t: 'a', color: '', bold: false }, { t: 'b', color: 'var(--ansi-1)', bold: true }, { t: 'c', color: '', bold: false }]);
	assert.deepEqual(pieces('\x1b[92ma\x1b[38;5;196mb\x1b[38;2;1;2;999mc\x1b[48;5;1md\x1b[me').map((p) => p.color), ['var(--ansi-10)', 'rgb(255,0,0)', 'rgb(1,2,255)', 'rgb(1,2,255)', '']);
	assert.equal(pieces('\x1b[38;5;244mx')[0].color, 'rgb(128,128,128)');
});

test('a row', () => {
	const f = (o) => Object.entries(o).map(([name, value]) => ({ name, value }));
	assert.deepEqual(rowOf({ text: '{}', message: 'done', fields: f({ level: 'info', msg: 'done', ms: '14', path: '/x' }) }), [{ t: 'done' }, { t: '  ms=14 path=/x', mu: true }]);
	assert.deepEqual(rowOf({ text: '{"a":1}', fields: f({ a: '1' }) }), [{ t: 'a=1', mu: true }]);
	assert.deepEqual(rowOf({ text: '{}', fields: [] }), [{ t: '{}' }]);
	assert.deepEqual(mark([{ t: 'a Time time', mu: true }], 'TIME'), [{ t: 'a ', mu: true }, { t: 'Time', mu: true, hit: true }, { t: ' ', mu: true }, { t: 'time', mu: true, hit: true }]);
	assert.deepEqual(mark([{ t: 'İ x' }], 'x'), [{ t: 'İ x' }]);
});

test('the time is short, in the given time zone, with the day only when it is another', () => {
	const now = Date.parse('2026-12-28T18:00:00Z');
	assert.equal(when('2026-12-28T15:20:22.146793757Z', 'UTC', now), '15:20:22');
	assert.equal(when('2026-12-28T15:20:22Z', 'America/New_York', now), '10:20:22');
	assert.match(when('2026-12-27T15:20:22Z', 'UTC', now), /27.* 15:20:22$/);
	assert.match(when('2025-12-28T15:20:22Z', 'UTC', now), /28.* 15:20:22$/);
	assert.equal(when('2026-12-28T15:20:22Z', 'No/Zone', now), '15:20:22');
	assert.equal(when('', 'UTC', now), '');
});

test('the lines around one', () => {
	const f = around({ ...F, level: 'error', search: 'x' }, L('a/b@1.0', '2026-12-28T15:20:22Z'));
	assert.deepEqual(f, { of: ['photos'], level: 'all', time: 'range', since: '2026-12-28T15:19:22.000Z', until: '2026-12-28T15:21:22.000Z', search: '', line: 'a/b@1.0' });
});

test('a linked system from before the viewer sends no log names: each container still has its own', () => {
	const old = [{ name: 'photos', containers: [{ name: 'photos_server', service: 'server' }, { name: 'photos_db', service: 'db' }] }];
	assert.equal(logName(old[0].containers[0]), 'photos_server');
	assert.deepEqual(picked(['photos'], old), ['photos/photos_server', 'photos/photos_db']);
});

test('live reads keep container starts and never widen time filters', () => {
	const now = Date.parse('2026-12-28T15:00:00Z'), cutoff = now - 5000;
	assert.equal(liveQuery({ ...F, time: 'start' }, now, cutoff).since, 'start');
	assert.equal(liveQuery({ ...F, time: 'start' }, now, cutoff).newer, new Date(cutoff).toISOString());
	for (const since of ['2026-12-28T14:59', '2026-12-28T14:59:59Z']) {
		assert.equal(liveQuery({ ...F, time: 'range', since }, now, cutoff).since, since);
	}
	assert.equal(liveQuery({ ...F, time: '1h' }, now, cutoff).since, new Date(cutoff).toISOString());
});
