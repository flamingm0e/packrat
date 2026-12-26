// The 3-2-1 check on Backups (Phase 18 part 4).

export const needsLook = (i) => i.state === 'bad' || i.state === 'late';

/** The lists: key, label, which items. */
export const SHOW = [
	['all', 'All', () => true],
	['look', 'Need a look', needsLook],
	['none', 'No offsite copy', (i) => i.state !== 'skip' && !i.offsite],
	['skip', 'Not needed', (i) => i.state === 'skip']
];

export const kindOf = (i) => ({ share: 'Share', stack: 'Stack', dataset: 'Dataset', volume: 'ZFS volume' })[i.kind] ?? i.kind;

/** A newer check with the sizes measured before: only a full read measures. */
export const keepSizes = (v, old) => ({ ...v, items: v.items.map((i) => {
	const was = i.bytes == null && old?.items.find((x) => x.id === i.id);
	return was ? { ...i, bytes: was.bytes, partial: was.partial } : i;
}) });

/** What "Back it up…" fills in: a restic plan's form, or null for a ZFS
 *  volume, which only replication can copy. */
export function preset(i) {
	if (i.kind === 'volume') return null;
	return { sources: i.kind === 'stack' ? [] : [...i.folders], stacks: i.kind === 'stack' ? [{ name: i.name, folders: [], left_out: [], stop: false }] : [] };
}
