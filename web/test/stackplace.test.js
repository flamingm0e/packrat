import { test } from 'node:test';
import assert from 'node:assert/strict';
import { newIn, parents, unitsOf, usualParent } from '../src/lib/stackplace.js';

const ds = (name, mountpoint, more = {}) => ({ name, type: 'filesystem', props: { mountpoint: { value: mountpoint }, mounted: { value: 'yes' }, ...more } });

test('a new dataset in the pool, or in any dataset of it', () => {
	const pool = { name: 'tank', mountpoint: '/mnt/tank/' };
	const list = unitsOf(pool, 'dataset', { datasets: [ds('tank', '/mnt/tank'), ds('tank/docker', '/mnt/tank/docker'), ds('tank/far', '/srv/far', { mounted: { value: 'no' } }),
		ds('tank/locked', '/mnt/tank/locked', { keystatus: { value: 'unavailable' } }), ds('tank/none', 'none'), { name: 'tank/vm', type: 'volume', props: {} }] });
	assert.deepEqual(list, [{ id: 'tank/docker', path: '/mnt/tank/docker', use: true }, { id: 'tank/far', path: '/srv/far', use: false }]);
	assert.deepEqual(parents(pool, list).map((p) => p.label), ['tank', 'tank/docker', 'tank/far']);
	assert.equal(usualParent(pool, list), '');
	assert.deepEqual(newIn(pool, list, '', 'app'), { id: 'tank/app', path: '/mnt/tank/app' });
	assert.deepEqual(newIn(pool, list, 'tank/docker', 'app'), { id: 'tank/docker/app', path: '/mnt/tank/docker/app' });
	assert.deepEqual(newIn(pool, list, 'tank/far', 'app'), { id: 'tank/far/app', path: '/srv/far/app' });
	assert.equal(usualParent(pool, [{ id: 'tank/apps' }]), 'tank/apps');
});

test('the same for Btrfs subvolumes', () => {
	const pool = { name: 'fast', mountpoint: '/mnt/fast' };
	const list = unitsOf(pool, 'subvolume', { overview: { mount: '/mnt/fast', subvolumes: [{ path: 'apps' }, { path: '.snapshots/x' }, { path: 'old', read_only: true }] } });
	assert.deepEqual(list, [{ id: 'apps', path: '/mnt/fast/apps', use: true }]);
	assert.equal(usualParent(pool, list), 'apps');
	assert.deepEqual(newIn(pool, list, 'apps', 'app'), { id: 'fast/apps/app', path: '/mnt/fast/apps/app' });
	assert.deepEqual(newIn(pool, list, '', 'app'), { id: 'fast/app', path: '/mnt/fast/app' });
});
