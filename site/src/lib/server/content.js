// Build-time content: the guide from ../docs, the release being published
// and the release key. Runs only while the site is prerendered.
import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { Marked } from 'marked';
import { GROUPS } from '#lib/nav.js';

const ROOT = path.resolve(process.cwd(), '..');
const DOCS = path.join(ROOT, 'docs');

// ---- the release ----------------------------------------------------------

// The release the site is built for: PACKRAT_RELEASE (the manifest
// `make site` passes), else the newest one in dist/ (a local preview).
function readRelease() {
	let file = process.env.PACKRAT_RELEASE;
	if (!file) {
		const dist = path.join(ROOT, 'dist');
		const found = fs.existsSync(dist)
			? fs
					.readdirSync(dist)
					.filter((d) => /^v\d+\.\d+\.\d+$/.test(d) && fs.existsSync(path.join(dist, d, 'release.json')))
					.sort((a, b) => cmp(b, a))
			: [];
		if (found.length) file = path.join(dist, found[0], 'release.json');
	}
	if (!file) return { version: 'v0.0.0', minor: 'v0.0', date: '', files: [] };
	const m = JSON.parse(fs.readFileSync(file, 'utf8'));
	return { version: m.version, minor: m.version.split('.').slice(0, 2).join('.'), date: m.date, files: m.files };
}

function cmp(a, b) {
	const pa = a.slice(1).split('.').map(Number), pb = b.slice(1).split('.').map(Number);
	for (let i = 0; i < 3; i++) if (pa[i] !== pb[i]) return pa[i] - pb[i];
	return 0;
}

export const release = readRelease();

// The release key, from internal/release/pubkey.go: base64, and the
// fingerprint packratd and `dev/release keygen` print.
export const releaseKey = (() => {
	const src = fs.readFileSync(path.join(ROOT, 'internal/release/pubkey.go'), 'utf8');
	const bytes = Buffer.from((src.match(/0x[0-9a-f]{2}/g) ?? []).map((h) => parseInt(h, 16)));
	return { base64: bytes.toString('base64'), fingerprint: 'sha256:' + crypto.createHash('sha256').update(bytes).digest('hex').slice(0, 16) };
})();

// ---- the guide ------------------------------------------------------------

// A heading's id, as Gitea and GitHub make it, so the guide's own
// #anchors keep working.
export function slugify(text) {
	return text
		.toLowerCase()
		.trim()
		.replace(/<[^>]+>/g, '')
		.replace(/[^\p{L}\p{N}\s_-]/gu, '')
		.replace(/\s/g, '-');
}

const strip = (s) =>
	s.replace(/`([^`]*)`/g, '$1').replace(/\*\*([^*]+)\*\*/g, '$1').replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/[*_]/g, '');

const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

// Where a link in docs/<from>.md goes on the site. Pages are folders
// (/docs/<ver>/<slug>/), the contents page is the version's folder.
// Links out of docs/ go to the license or nowhere (null: text only).
export function rewriteHref(href, from) {
	if (/^(https?:|mailto:|#)/.test(href)) return href;
	const up = from === 'README' ? '' : '../';
	const [p, hash] = href.split('#');
	const anchor = hash ? '#' + hash : '';
	if (p === '../LICENSE') return 'https://www.gnu.org/licenses/gpl-3.0.html';
	if (p.startsWith('../')) return null;
	if (p.startsWith('images/')) return up + p;
	const m = p.match(/^([a-z0-9-]+)\.md$/);
	if (m) return (m[1] === 'README' ? up || './' : up + m[1] + '/') + anchor;
	return href;
}

function render(slug, md) {
	const toc = [];
	const seen = new Map();
	const marked = new Marked({ gfm: true });
	marked.use({
		renderer: {
			heading({ tokens, depth, text }) {
				const html = this.parser.parseInline(tokens);
				let id = slugify(strip(text));
				const n = seen.get(id) ?? 0;
				seen.set(id, n + 1);
				if (n) id += '-' + n;
				if (depth === 2 || depth === 3) toc.push({ id, text: strip(text), depth });
				if (depth === 1) return `<h1 id="${id}">${html}</h1>\n`;
				return `<h${depth} id="${id}"><a class="anchor" href="#${id}" aria-hidden="true" tabindex="-1">#</a>${html}</h${depth}>\n`;
			},
			link({ href, title, tokens }) {
				const inner = this.parser.parseInline(tokens);
				const to = rewriteHref(href, slug);
				if (to === null) return inner;
				return `<a href="${esc(to)}"${title ? ` title="${esc(title)}"` : ''}>${inner}</a>`;
			},
			image({ href, text }) {
				const src = rewriteHref(href, slug) ?? href;
				return `<a class="shot" href="${esc(src)}"><img src="${esc(src)}" alt="${esc(text)}" loading="lazy"></a>`;
			},
			code({ text, lang }) {
				const l = (lang || '').trim();
				const label = l || 'text';
				return `<div class="code"><div class="code-bar"><span>${esc(label)}</span><button type="button" class="copy">Copy</button></div><pre><code>${esc(text)}</code></pre></div>\n`;
			},
			table(token) {
				const cell = (c) => this.parser.parseInline(c.tokens);
				const head = token.header.map((c, i) => `<th${token.align[i] ? ` style="text-align: ${token.align[i]}"` : ''}>${cell(c)}</th>`).join('');
				const rows = token.rows.map((r) => '<tr>' + r.map((c) => `<td>${cell(c)}</td>`).join('') + '</tr>').join('\n');
				return `<div class="table"><table><thead><tr>${head}</tr></thead><tbody>\n${rows}\n</tbody></table></div>\n`;
			}
		}
	});
	const html = marked.parse(md);
	const title = strip((md.match(/^# (.+)$/m) ?? [, slug])[1]);
	return { html, toc, title };
}

// The contents table in docs/README.md gives each page its name and
// what it covers.
function contents(readme) {
	const out = {};
	for (const m of readme.matchAll(/^\| \[(.+?)\]\(([a-z0-9-]+)\.md\) \| (.+?) \|$/gm)) out[m[2]] = { name: strip(m[1]), about: strip(m[3]) };
	return out;
}

function load() {
	const files = fs.readdirSync(DOCS).filter((f) => f.endsWith('.md'));
	const raw = Object.fromEntries(files.map((f) => [f.slice(0, -3), fs.readFileSync(path.join(DOCS, f), 'utf8')]));
	const names = contents(raw.README ?? '');
	const pages = {};
	for (const [slug, md] of Object.entries(raw)) {
		const r = render(slug, md);
		pages[slug] = { slug, ...r, name: names[slug]?.name ?? r.title, about: names[slug]?.about ?? '', md };
	}
	// Every page in a section, and no section names a missing page.
	const listed = GROUPS.flatMap((g) => g[2]);
	const problems = [];
	for (const s of Object.keys(pages)) if (s !== 'README' && !listed.includes(s)) problems.push(`docs/${s}.md is in no section of site/src/lib/nav.js`);
	for (const s of listed) if (!pages[s]) problems.push(`site/src/lib/nav.js lists ${s}, but there's no docs/${s}.md`);
	// Links land on a heading that exists, in another page or this one.
	for (const p of Object.values(pages)) {
		for (const m of p.md.matchAll(/\]\((?:([a-z0-9-]+)\.md)?#([^)\s]+)\)/g)) {
			const t = pages[m[1] ?? p.slug];
			if (t && !t.html.includes(`id="${m[2]}"`)) problems.push(`docs/${p.slug}.md links to ${m[1] ? m[1] + '.md' : ''}#${m[2]}, which isn't a heading there`);
		}
	}
	if (problems.length) throw new Error('The guide has problems:\n  ' + problems.join('\n  '));
	const order = listed;
	const groups = GROUPS.map(([name, about, slugs]) => ({ name, about, pages: slugs.map((s) => ({ slug: s, name: pages[s].name })) }));
	return { pages, order, groups };
}

export const guide = load();

// The search index for a version: each page and each of its sections,
// with the start of their text.
export function searchIndex() {
	const out = [];
	for (const slug of ['README', ...guide.order]) {
		const p = guide.pages[slug];
		const parts = p.md.split(/^(?=#{1,3} )/m);
		for (const part of parts) {
			const h = part.match(/^(#{1,3}) (.+)$/m);
			if (!h) continue;
			const text = strip(part.slice(h[0].length))
				.replace(/```[\s\S]*?```/g, ' ')
				.replace(/!\[[^\]]*\]\([^)]*\)/g, ' ')
				.replace(/[|#>-]+/g, ' ')
				.replace(/\s+/g, ' ')
				.trim();
			const head = strip(h[2]);
			out.push({ s: slug === 'README' ? '' : slug, p: p.name, h: h[1].length === 1 ? '' : head, id: h[1].length === 1 ? '' : slugify(head), t: text.slice(0, 400) });
		}
	}
	return out;
}
