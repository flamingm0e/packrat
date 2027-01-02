// What this browser remembers for the account. Every pin is kept, also one
// whose disk or remote isn't there now: saving must not lose it.
export function preferences(raw) {
	let value;
	try { value = JSON.parse(raw); } catch { /* use defaults */ }
	const pins = Array.isArray(value?.pins) ? value.pins : [];
	return {
		split: value?.split === true,
		hidden: value?.hidden === true,
		pins: pins.filter((p) => typeof p?.share === 'string' && typeof p.dir === 'string')
	};
}

// Only pins to a place in the current user's listing are shown.
export const available = (pins, places) => pins.filter((p) => places.some((place) => place.id === p.share));

// A folder's full path: a share is also a folder of its pool, so the same
// folder can be open under two places.
export const pathOf = (place, dir) => [place.root.replace(/\/$/, ''), dir].filter(Boolean).join('/');

// Whether a change in the folders at paths can show in the one open at
// folder: that folder itself, one above (its item counts) or one inside
// (which may have been moved or deleted).
export function touches(folder, paths) {
	if (folder == null) return false;
	const within = (a, b) => a === b || a.startsWith(b + '/');
	return paths.some((p) => within(folder, p) || within(p, folder));
}

// The ticks that still stand for an item in the list.
export const still = (checked, entries) => new Set(entries.filter((e) => checked.has(e.name)).map((e) => e.name));

// Never treat a historical or inaccessible view as a live destination.
export function destination(other, targets, share, dir) {
	if (!other || other.unavailable || (other.share === share && other.dir === dir)) return null;
	return targets.some((p) => p.id === other.share) ? other : null;
}

// The API streams the original. Avoid downloading large photos while
// scrolling a dense list. Grid mode opts into larger previews.
export function previewable(entry, view) {
	const limit = view === 'grid' ? 12 * 1024 * 1024 : 256 * 1024;
	return !entry.dir && entry.size > 0 && entry.size <= limit && /\.(jpe?g|png|gif|webp)$/i.test(entry.name);
}

// What the right-click menu offers, in groups (null is a line between two):
// on entries (the item under the pointer, or every ticked one when it's one
// of them), or on the folder itself when there are none. The same actions
// as the toolbar, under the same rules.
export function menuActions(entries, { readOnly, canCopy, canRestore, isBackup, canView }) {
	const one = entries.length === 1, first = entries[0];
	const groups = !entries.length
		? [[!readOnly && 'mkdir', !readOnly && 'upload', !readOnly && 'uploadFolder'], ['selectAll', 'refresh']]
		: [
			[one && first.dir && 'open', one && canView && 'view', one && !first.dir && 'details', one && !first.dir ? 'download' : (one || !isBackup) && 'zip'],
			[canRestore && 'restore', canCopy && 'copy', !readOnly && 'move', !readOnly && one && 'rename'],
			[!readOnly && 'delete']
		];
	return groups.map((g) => g.filter(Boolean)).filter((g) => g.length).flatMap((g, i) => (i ? [null, ...g] : g));
}

// The baseline stays unchanged for the whole Shift+click sequence.
export function rangeTicks(names, baseline, anchor, to) {
	const i = names.indexOf(anchor), j = names.indexOf(to);
	const range = i < 0 || j < 0 ? [to] : names.slice(Math.min(i, j), Math.max(i, j) + 1);
	return new Set([...baseline, ...range]);
}

// The server echoes the request it reviewed. Ignore a delayed reply if
// the picker now refers to another folder or selection.
export function matchesCopy(plan, picker) {
	return !!plan.move === !!picker.move && plan.place === picker.place && plan.to_place === picker.to && plan.to === picker.sub &&
		plan.paths.length === picker.paths.length && plan.paths.every((path, i) => path === picker.paths[i]);
}

// How a file opens here (owner, 2027-01-02): image, pdf, audio, video or
// text; '' is a file only to download. The server decides again, by the same
// types (internal/files/view.go) and by looking whether text is text.
const KINDS = {
	image: /\.(jpe?g|jfif|png|gif|webp|avif|bmp|ico|hei[cf]|svg)$/i,
	pdf: /\.pdf$/i,
	audio: /\.(mp3|m4a|aac|og[ga]|opus|flac|wav)$/i,
	video: /\.(mp4|m4v|webm|ogv|mov|mkv)$/i,
	text: /\.(te?xt|md|markdown|rst|log|csv|tsv|json[5cl]?|ya?ml|toml|ini|conf|cfg|cnf|config|properties|env|xml|xsl|plist|html?|xhtml|css|s[ac]ss|less|[cm]?[jt]sx?|svelte|vue|py|rb|php|pl|pm|lua|go|rs|c|h|cc|cpp|hpp|cs|java|kt|swift|r|jl|sql|sh|bash|zsh|fish|ps1|bat|cmd|service|timer|socket|mount|path|rules|nix|tf|hcl|gradle|patch|diff|srt|vtt|ass|nfo|m3u8?|cue|sfv|md5|sha(1|256|512)|tex|bib|ics|vcf|asc|pub|crt|pem|list|repo|desktop|lock|template|example|sample|bak)$/i
};
export const TEXT_MAX = 2 * 1024 * 1024;
export function viewKind(entry) {
	if (!entry || entry.dir) return '';
	for (const [kind, names] of Object.entries(KINDS)) {
		if (names.test(entry.name)) return kind === 'text' && entry.size > TEXT_MAX ? '' : kind;
	}
	// README, Dockerfile, .gitignore
	return /^\.?[^.]+$/.test(entry.name) && entry.size <= TEXT_MAX ? 'text' : '';
}

// A text file as the editor holds it, and back: the byte order mark and the
// line endings it came with are kept. mixed: it had more than one kind, and
// saving gives every line the most common one.
export function openText(raw) {
	const bom = raw.startsWith('\uFEFF'), text = bom ? raw.slice(1) : raw;
	const count = (re) => (text.match(re) ?? []).length;
	const crlf = count(/\r\n/g), kinds = [['\n', count(/\n/g) - crlf], ['\r\n', crlf], ['\r', count(/\r(?!\n)/g)]].filter(([, n]) => n);
	kinds.sort((a, b) => b[1] - a[1]);
	return { text: text.replace(/\r\n?/g, '\n'), bom, eol: kinds[0]?.[0] ?? '\n', mixed: kinds.length > 1 };
}
export const closeText = (text, { bom, eol }) => (bom ? '\uFEFF' : '') + (eol === '\n' ? text : text.replaceAll('\n', eol));

// A name for a copy beside a file: "app (copy).yaml", then "app (copy 2)".
export function copyName(name, n = 1) {
	const dot = name.lastIndexOf('.'), at = dot > 0 ? dot : name.length;
	return `${name.slice(0, at)} (copy${n > 1 ? ' ' + n : ''})${name.slice(at)}`;
}

// What was dropped from the computer: files with their path, and every
// folder, empty ones too. Called in the drop event itself: the browser
// empties its list right after.
export function dropped(data) {
	const entries = [...(data.items ?? [])].filter((i) => i.kind === 'file').map((i) => i.webkitGetAsEntry?.()).filter(Boolean);
	const out = { files: [], dirs: [], failed: [] };
	if (!entries.length) {
		out.files = [...data.files].map((file) => ({ file, path: file.name }));
		return Promise.resolve(out);
	}
	const ask = (fn) => new Promise((ok, no) => fn(ok, no));
	async function walk(e, parent) {
		const path = parent + e.name;
		try {
			if (e.isFile) out.files.push({ file: await ask((ok, no) => e.file(ok, no)), path });
			else {
				out.dirs.push(path);
				const reader = e.createReader();
				for (;;) { // about a hundred at a time
					const some = await ask((ok, no) => reader.readEntries(ok, no));
					if (!some.length) break;
					for (const x of some) await walk(x, path + '/');
				}
			}
		} catch { out.failed.push(path); }
	}
	return (async () => { for (const e of entries) await walk(e, ''); return out; })();
}

// What's being dragged from one pane to the other (owner, 2027-01-02): a
// page can't read a drag's data before the drop, so it's kept here.
// from: the tab; folder: the full path the items are in; paths: theirs;
// move(share, dir): asks that tab to move them there.
export const DRAG = 'application/x-packrat-files';
export const dragging = { now: null };

// Whether what's dragged may be dropped in the tab at the folder with this
// full path: not in the tab it's from, where it is already, or in itself.
export const takes = (drag, tab, folder) =>
	!!drag && drag.from !== tab && drag.folder !== folder && !drag.paths.some((p) => folder === p || folder.startsWith(p + '/'));
