import fs from 'node:fs';
import path from 'node:path';
import { error } from '@sveltejs/kit';
import { release } from '#lib/server/content.js';

// The guide's pictures, from docs/images, built into each version's folder.
const DIR = path.resolve(process.cwd(), '../docs/images');
const TYPES = { '.png': 'image/png', '.jpg': 'image/jpeg', '.svg': 'image/svg+xml', '.gif': 'image/gif', '.webp': 'image/webp' };

export const prerender = true;
export const trailingSlash = 'never';

export function entries() {
	const files = fs.readdirSync(DIR).filter((f) => TYPES[path.extname(f)]);
	return [release.minor, 'latest'].flatMap((ver) => files.map((file) => ({ ver, file })));
}

export function GET({ params }) {
	const type = TYPES[path.extname(params.file)];
	if (!type || params.file.includes('/') || !fs.existsSync(path.join(DIR, params.file))) error(404, 'No such picture');
	return new Response(fs.readFileSync(path.join(DIR, params.file)), { headers: { 'content-type': type } });
}
