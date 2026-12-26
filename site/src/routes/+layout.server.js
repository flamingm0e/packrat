import { release } from '#lib/server/content.js';

export function load() {
	return { release: { version: release.version, minor: release.minor } };
}
