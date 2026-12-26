import { json } from '@sveltejs/kit';
import { release, searchIndex } from '#lib/server/content.js';

export const prerender = true;
export const trailingSlash = 'never';

export function entries() {
	return [{ ver: release.minor }, { ver: 'latest' }];
}

export function GET() {
	return json(searchIndex());
}
