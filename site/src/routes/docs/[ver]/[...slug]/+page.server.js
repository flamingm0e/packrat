import { error } from '@sveltejs/kit';
import { guide, release } from '#lib/server/content.js';

// This build's guide: at its version (v1.1) and as the latest.
const VERSIONS = [release.minor, 'latest'];

export function entries() {
	return VERSIONS.flatMap((ver) => ['', ...guide.order].map((slug) => ({ ver, slug })));
}

export function load({ params }) {
	const slug = params.slug.replace(/\/$/, '') || 'README';
	const p = guide.pages[slug];
	if (!VERSIONS.includes(params.ver) || !p) error(404, 'No such page in the guide');
	const i = guide.order.indexOf(slug);
	const near = (j) => (j >= 0 && j < guide.order.length ? { slug: guide.order[j], name: guide.pages[guide.order[j]].name } : null);
	const group = guide.groups.find((g) => g.pages.some((x) => x.slug === slug));
	return {
		ver: params.ver,
		shows: release.minor,
		slug: slug === 'README' ? '' : slug,
		title: p.title,
		name: p.name,
		about: p.about,
		html: p.html,
		toc: p.toc,
		groups: guide.groups,
		group: group?.name ?? '',
		prev: slug === 'README' ? null : i === 0 ? { slug: '', name: 'Contents' } : near(i - 1),
		next: slug === 'README' ? near(0) : near(i + 1)
	};
}
