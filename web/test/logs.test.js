import test from 'node:test';
import assert from 'node:assert/strict';
import { around, fresh, fromURL, toCommand, toQuery, toURL } from '../src/lib/logs.js';

const f = (o) => ({ ...fromURL(new URLSearchParams()), ...o });

test('the address keeps the filters', () => {
	assert.equal(toURL(f()), '');
	const a = f({ level: 'all', service: 'smb', time: 'range', since: '2026-12-28T14:00', until: '2026-12-28T15:00', search: 'a b&c' });
	assert.deepEqual(fromURL(new URLSearchParams(toURL(a))), a);
	// what isn't a filter is the default
	assert.deepEqual(fromURL(new URLSearchParams('level=x&time=y')), f());
	// a range's times go with the range
	assert.equal(toURL(f({ since: '2026-12-28T14:00' })), '');
});

test('what the API is asked', () => {
	const now = Date.parse('2026-12-28T20:00:00Z');
	assert.deepEqual(toQuery(f(), now), { level: 'warning' });
	assert.deepEqual(toQuery(f({ time: 'before', level: 'error' }), now), { level: 'error', boot: '-1' });
	assert.deepEqual(toQuery(f({ time: '1h', service: 'kernel', search: ' sde ' }), now), { level: 'warning', service: 'kernel', search: 'sde', boot: 'all', since: '2026-12-28T19:00:00.000Z' });
	assert.deepEqual(toQuery(f({ time: 'range', since: '2026-12-28T14:00' }), now), { level: 'warning', boot: 'all', since: '2026-12-28T14:00' });
});

test('the same from a terminal', () => {
	assert.equal(toCommand(f()), 'pkr logs --level warning');
	assert.equal(toCommand(f({ level: 'all', service: 'smb', search: "it's a" }), true), "pkr logs --service smb --search='it'\\''s a' --follow");
	assert.equal(toCommand(f({ level: 'all', service: 'kernel', time: 'before' })), 'pkr logs --kernel --boot -1');
	assert.equal(toCommand(f({ level: 'all', time: '24h' })), 'pkr logs --since 24h');
	// a range with no times yet; cmd/pkr's tests run this one (#423)
	assert.equal(toCommand(f({ time: 'range' }), true), 'pkr logs --level warning --boot all --follow');
});

test('pages that meet', () => {
	assert.deepEqual(fresh([{ id: 'a' }, { id: 'b' }], [{ id: 'b' }, { id: 'c' }]), [{ id: 'c' }]);
	const u = new URLSearchParams(around({ id: 's=1;i=2', time: '2026-12-28T20:00:00.5Z' }).split('?')[1]);
	assert.equal(u.get('since'), '2026-12-28T19:59:00.500Z');
	assert.equal(u.get('line'), 's=1;i=2');
	assert.equal(u.get('level'), 'all');
});
