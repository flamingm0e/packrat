import { test } from 'node:test';
import assert from 'node:assert/strict';
import { pill, summary, commands, request } from '../src/lib/recovery.js';

const g = (key, ...items) => ({ key, title: key, state: 'restored', commands: [], files: [], items: items.map(([name, state, why]) => ({ name, state, why })) });

test('a group says what comes back', () => {
	assert.deepEqual(pill(g('pools', ['a', 'restored'], ['b', 'restored'], ['c', 'missing'])), ['2 imported, 1 missing', 'warn']);
	assert.deepEqual(pill(g('shares', ['a', 'restored'], ['b', 'waits'])), ['1 restored, 1 waits', 'warn']);
	assert.deepEqual(pill(g('users', ['a', 'question'], ['b', 'restored'])), ['1 question', 'warn']);
	assert.deepEqual(pill(g('jobs', ['a', 'restored'])), ['Restored, paused', 'ok']);
	assert.deepEqual(pill(g('users', ['a', 'here'])), ['Already here', 'idle']);
	assert.deepEqual(pill({ ...g('jobs', ['a', 'restored']), state: 'left-out' }), ['Left out', 'idle']);
});

test('names with the same reason share a line, plain ones first', () => {
	assert.deepEqual(summary(g('shares', ['old', 'waits', 'waits for vault'], ['a', 'restored'], ['b', 'restored'])), ['a, b', 'old: waits for vault']);
});

test('the commands leave out what was left out', () => {
	const a = { ...g('pools'), commands: ['zpool import x'] }, b = { ...g('users'), state: 'left-out', commands: ['useradd y'] };
	assert.equal(commands({ groups: [a, b], packages: { plan: { commands: ['apt-get install restic'] } } }), '# Installed first\napt-get install restic\n# pools\nzpool import x');
});

test('a repository as the API wants it', () => {
	const f = { kind: 'rest', url: 'https://b.lan:8000/nas', keyId: '', key: '', own: false, pem: '', password: 'p' };
	assert.deepEqual(request(f), { repo: { kind: 'rest', url: 'https://b.lan:8000/nas/' }, password: 'p' });
	assert.equal(request({ kind: 'rclone', conf: '[box]\ntype = sftp', path: 'nas', password: 'p' }).repo.remote, 'box');
});
