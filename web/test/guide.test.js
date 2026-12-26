import { test } from 'node:test';
import assert from 'node:assert/strict';
import { guideFor } from '../src/lib/guide.js';

test('the guide link opens the public site at the running minor version', () => {
	assert.equal(guideFor('/shares', 'v1.1.1'), 'https://packrat.jmf.tech/docs/v1.1/shares/');
	assert.equal(guideFor('/storage/disks/abc', 'v1.2.0'), 'https://packrat.jmf.tech/docs/v1.2/web-ui/#disk-details');
	assert.equal(guideFor('/storage/disks', 'v1.5.0'), 'https://packrat.jmf.tech/docs/v1.5/disks/');
	assert.equal(guideFor('/', 'v1.1.1'), 'https://packrat.jmf.tech/docs/v1.1/web-ui/#overview');
	assert.equal(guideFor('/somewhere-else', 'v1.1.1'), 'https://packrat.jmf.tech/docs/v1.1/');
});

test('a development or beta build opens the latest guide', () => {
	assert.equal(guideFor('/jobs', 'v1.1.1-3-gabc123'), 'https://packrat.jmf.tech/docs/latest/jobs/');
	assert.equal(guideFor('/jobs', 'v1.2.0-beta.1'), 'https://packrat.jmf.tech/docs/latest/jobs/');
	assert.equal(guideFor('/jobs', undefined), 'https://packrat.jmf.tech/docs/latest/jobs/');
});
