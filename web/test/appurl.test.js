import { test } from 'node:test';
import assert from 'node:assert/strict';
import { appUrl, byDomain, nearest } from '../src/lib/appurl.js';

const app = { port: 8096, scheme: 'http', proxy_names: ['jellyfin.lan', 'jellyfin.example.com'] };

test('by a domain name, an app opens at its reverse proxy name', () => {
	assert.equal(appUrl(app, 'nas.example.com'), 'https://jellyfin.example.com');
	assert.equal(appUrl(app, 'nas.lan'), 'https://jellyfin.lan');
	assert.equal(appUrl(app, 'nas.example.org'), 'https://jellyfin.lan'); // nothing in common: the first
	assert.equal(nearest(['a.example.com', 'b.example.com'], 'nas.example.com'), 'a.example.com');
});

test('by an address or a LAN name, or without a proxy name, it opens its port', () => {
	assert.equal(appUrl(app, '192.168.1.10'), 'http://192.168.1.10:8096');
	assert.equal(appUrl(app, '[fd00::1]'), 'http://[fd00::1]:8096');
	assert.equal(appUrl(app, 'vault-01'), 'http://vault-01:8096');
	assert.equal(appUrl(app, 'vault-01.local'), 'http://vault-01.local:8096');
	assert.equal(appUrl({ port: 8443, scheme: 'https' }, 'nas.example.com'), 'https://nas.example.com:8443');
	assert.equal(byDomain('localhost'), false);
});

test('an address of its own goes first, and nothing to open is empty', () => {
	assert.equal(appUrl({ ...app, url: 'https://tv.example.com' }, 'nas.example.com'), 'https://tv.example.com');
	assert.equal(appUrl({}, 'nas.example.com'), '');
});
