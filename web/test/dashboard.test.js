import { test } from 'node:test';
import assert from 'node:assert/strict';
import { shape, settle, fitsDashboard, maintenanceState } from '../src/lib/desktop/apps.js';

test('north and corner resize keep the widget within the saved grid limits', () => {
	const w = { id: 'note', x: 0, y: 2, w: 12, h: 24 };
	for (const mode of ['n', 'nw', 'ne', 's']) {
		const resized = shape(w, mode, 0, mode === 's' ? 1 : -1);
		assert.equal(resized.h, 24);
		assert.ok(fitsDashboard(settle([{ ...w, ...resized }])));
	}
	assert.ok(fitsDashboard(Array(60).fill(w)));
	assert.equal(fitsDashboard(Array(61).fill(w)), false);
	assert.equal(fitsDashboard([{ ...w, y: 1001 }]), false);
});

test('maintenance distinguishes queued work, unknown progress and non-success states', () => {
	assert.equal(maintenanceState({ state: 'waiting', progress: -1 }), 'waiting');
	assert.equal(maintenanceState({ state: 'running', progress: -1 }), 'running');
	assert.equal(maintenanceState({ state: 'running', progress: 0 }), 'running · 0%');
	assert.equal(maintenanceState({ state: 'canceled', outcome: 'warn' }), 'canceled');
	assert.equal(maintenanceState({ state: 'skipped', outcome: 'error' }), 'skipped');
	assert.equal(maintenanceState({ state: 'done', outcome: 'error' }), 'failed');
});
