import { guide } from '#lib/server/content.js';
import { downloads } from '#lib/server/download.js';

export function load() {
	return { groups: guide.groups, pages: guide.order.length, dl: downloads() };
}
