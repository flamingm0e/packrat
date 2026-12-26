import { test } from 'node:test';
import assert from 'node:assert/strict';
import { rows } from '../src/lib/singledisks.js';

test('single disks: shape, space, exFAT, read-only, a name a pool has', () => {
	const places = [
		{ name: 'scratch', root: '/mnt/disk/scratch', engine: 'xfs' },
		{ name: 'travel', root: '/mnt/disk/travel', engine: 'exfat', mount_read_only: true },
		{ name: 'docker', root: '/var/lib/docker', engine: 'ext4' },
		{ name: 'tank', root: '/media/tank', engine: 'ext4' }
	];
	const disks = [{ name: 'sdj', partitions: [{ mountpoints: ['/mnt/disk/scratch'], fs_size_bytes: 100, fs_used_bytes: 40 }] }, { name: 'sdk' }];
	const r = rows(places, disks, [{ name: 'tank' }]);
	assert.deepEqual(r.map((x) => [x.name, x.mountpoint, x.fat, x.ro]), [
		['scratch', '/mnt/disk/scratch', false, false],
		['travel', '/mnt/disk/travel', true, true],
		['/media/tank', '/media/tank', false, false]
	]);
	assert.equal(r[0].size_bytes - r[0].used_bytes, 60);
});
