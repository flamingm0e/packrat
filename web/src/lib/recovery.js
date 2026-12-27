// The words of a settings backup's review (Phase 18 part 2).

const n = (g, state) => g.items.filter((i) => i.state === state).length;
const REST = { jobs: 'Restored, paused', stacks: 'Listed, not started', remote: 'Restored, turned off' };

// A group's pill: [text, color].
export function pill(g) {
	if (g.state === 'left-out') return ['Left out', 'idle'];
	if (g.fixed) return [g.key === 'network' ? 'Not changed' : 'Can’t be restored', 'idle'];
	const q = n(g, 'question');
	if (q) return [`${q} ${q === 1 ? 'question' : 'questions'}`, 'warn'];
	const back = n(g, 'restored'), waits = n(g, 'waits'), gone = n(g, 'missing'), other = n(g, 'differs');
	const bits = [];
	if (g.key === 'pools') {
		if (back) bits.push(`${back} imported`);
		if (gone) bits.push(`${gone} missing`);
	} else if (waits) {
		if (back) bits.push(`${back} restored`);
		bits.push(`${waits} ${waits === 1 ? 'waits' : 'wait'}`);
	}
	if (bits.length) return [bits.join(', '), gone || waits ? 'warn' : 'ok'];
	if (back) return [REST[g.key] ?? 'Restored', 'ok'];
	return other ? ['Differs, not changed', 'idle'] : ['Already here', 'idle'];
}

// What is in a group: the names that need no words first, then the others
// each with why.
export function summary(g) {
	const by = new Map();
	for (const i of g.items) {
		const why = i.why || { here: 'already here' }[i.state] || '';
		by.set(why, [...(by.get(why) ?? []), i.name]);
	}
	return [...by].sort((a, b) => (a[0] ? 1 : 0) - (b[0] ? 1 : 0)).map(([why, names]) => names.join(', ') + (why ? `: ${why}` : ''));
}

// Everything the restore runs and writes, as one text.
export function commands(r) {
	const out = [];
	if (r.packages?.plan) out.push('# Installed first', ...r.packages.plan.commands);
	for (const g of r.groups) {
		if (g.state === 'left-out' || !(g.commands.length + g.files.length)) continue;
		out.push(`# ${g.title}`, ...g.commands, ...g.files.map((f) => `~ ${f}`));
	}
	return out.join('\n');
}

// The request for a kind of repository, from the form.
export function request(f) {
	const q = { repo: { kind: f.kind }, password: f.password };
	const keys = () => { if (f.keyId.trim() || f.key) Object.assign(q, { key_id: f.keyId.trim(), key: f.key }); };
	if (f.kind === 'local') Object.assign(q, { pool: f.pool, old_off: f.oldOff, repo: { kind: 'local', path: f.path.trim() } });
	if (f.kind === 'rest') {
		q.repo.url = f.url.trim().replace(/\/*$/, '/');
		if (f.own && f.pem.trim()) q.cacert_pem = f.pem;
		keys();
	}
	if (f.kind === 's3' || f.kind === 'b2') {
		Object.assign(q.repo, { bucket: f.bucket.trim(), prefix: f.prefix.trim() });
		if (f.kind === 's3') { q.repo.endpoint = f.endpoint.trim(); q.region = f.region.trim(); }
		keys();
	}
	if (f.kind === 'rclone') {
		const m = /^\s*\[([^\]]+)\]/m.exec(f.conf);
		Object.assign(q.repo, { remote: m?.[1] ?? '', path: f.path.trim() });
		q.rclone_conf = f.conf;
	}
	if (f.kind === 'linked') q.repo.system = f.system;
	return q;
}
