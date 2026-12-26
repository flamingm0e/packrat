import { downloads } from '#lib/server/download.js';

export function load() {
	return { dl: downloads() };
}
