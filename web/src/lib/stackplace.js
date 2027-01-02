// Where a stack or a new share can go on a pool: its datasets or subvolumes,
// and a new one inside any of them (owner, 2026-12-26).

const top = (pool) => pool.mountpoint.replace(/\/$/, '');

/** The pool's datasets or subvolumes from the API's answer: id, its path, and
 *  whether files can go in it now (use) or a new one can be made in it. */
export function unitsOf(pool, kind, r) {
	if (kind === 'dataset') {
		return r.datasets
			.filter((d) => d.type === 'filesystem' && d.name !== pool.name && d.props?.mountpoint?.value?.startsWith('/') && d.props.keystatus?.value !== 'unavailable')
			.map((d) => ({ id: d.name, path: d.props.mountpoint.value, use: d.props.mounted?.value === 'yes' }));
	}
	const mount = r.overview.mount.replace(/\/$/, '');
	return r.overview.subvolumes.filter((s) => !s.read_only && !s.path.startsWith('.')).map((s) => ({ id: s.path, path: `${mount}/${s.path}`, use: true }));
}

/** What a new one can be made in: the pool itself, then each in it. */
export const parents = (pool, list) => [{ id: '', label: pool.name, path: top(pool) }, ...list.map((u) => ({ id: u.id, label: u.id.startsWith(`${pool.name}/`) ? u.id : `${pool.name}/${u.id}`, path: u.path }))];

/** Where a new one goes unless something else is picked: apps, when the pool has it. */
export const usualParent = (pool, list) => list.find((u) => u.id === `${pool.name}/apps` || u.id === 'apps')?.id ?? '';

/** The new dataset or subvolume: its full name, as the API takes it, and its folder. */
export function newIn(pool, list, parent, name) {
	const p = parents(pool, list).find((x) => x.id === parent) ?? parents(pool, list)[0];
	return { id: `${p.label}/${name}`, path: `${p.path.replace(/\/$/, '')}/${name}` };
}
