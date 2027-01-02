// What this browser remembers for the account. Every pin is kept, also one
// whose disk or remote isn't there now: saving must not lose it.
export function preferences(raw) {
	let value;
	try { value = JSON.parse(raw); } catch { /* use defaults */ }
	const pins = Array.isArray(value?.pins) ? value.pins : [];
	return {
		split: value?.split === true,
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
export function menuActions(entries, { readOnly, canCopy, canRestore, isBackup }) {
	const one = entries.length === 1, first = entries[0];
	const groups = !entries.length
		? [[!readOnly && 'mkdir', !readOnly && 'upload', !readOnly && 'uploadFolder'], ['selectAll', 'refresh']]
		: [
			[one && (first.dir ? 'open' : 'details'), one && !first.dir ? 'download' : (one || !isBackup) && 'zip'],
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
	return plan.place === picker.place && plan.to_place === picker.to && plan.to === picker.sub &&
		plan.paths.length === picker.paths.length && plan.paths.every((path, i) => path === picker.paths[i]);
}
