// A reverse proxy name's sign-in (Phase 25), as the forms hold it, and as
// the API and pkr take it.
export const noRule = () => ({ require: false, anyone: false, groups: [], people: [], tell: false, header: 'Remote-User', skip: '' });

export function ruleOf(s) {
	if (!s) return noRule();
	return { require: true, anyone: !!s.anyone, groups: [...(s.groups ?? [])], people: [...(s.people ?? [])], tell: !!s.tell, header: s.header || 'Remote-User', skip: (s.skip ?? []).join(' ') };
}

const paths = (r) => r.skip.split(/[\s,]+/).filter(Boolean);

export function ruleQuery(r) {
	if (!r.require) return { require: false };
	return { require: true, anyone: r.anyone, groups: r.anyone ? [] : [...r.groups], people: r.anyone ? [] : [...r.people], tell: r.tell, ...(r.tell ? { header: r.header.trim() } : {}), skip: paths(r) };
}

// ruleReady: it says who may come in.
export const ruleReady = (r) => !r.require || r.anyone || r.groups.length + r.people.length > 0;

const quote = (s) => (/^[\p{L}\p{N}@.,:_+-]*$/u.test(s) ? s : `'${s.replaceAll("'", `'\\''`)}'`);

export function ruleFlags(r) {
	if (!r.require) return ' --no-signin';
	const who = r.anyone ? 'anyone' : [...r.groups.map((g) => `group:${g}`), ...r.people].join(',');
	let s = ` --signin ${who ? quote(who) : 'WHO'}`;
	if (r.tell) s += ' --tell-user' + (r.header.trim() !== 'Remote-User' ? ` --user-header ${r.header.trim()}` : '');
	const p = paths(r);
	return p.length ? `${s} --skip-paths '${p.join(',')}'` : s;
}

// whoText is a name's sign-in in the list.
export function whoText(r) {
	if (r.self) return 'Packrat’s own';
	if (!r.signin) return 'Not asked';
	if (r.signin.anyone) return 'Anyone who can sign in';
	return [...(r.signin.groups ?? []), ...(r.signin.people ?? [])].join(', ');
}

export const provider = (s) => (s?.provider === 'oidc' ? 'the provider' : 'Pocket ID');

export function signinState(s) {
	if (!s) return ['Not set up', 'idle'];
	if (!s.running) return ['Not running', 'err'];
	if (s.answers === false) return [`${s.provider === 'oidc' ? 'The provider' : 'Pocket ID'} doesn’t answer`, 'err'];
	return [s.names ? `On · ${s.names} ${s.names === 1 ? 'name' : 'names'}` : 'Ready', 'ok'];
}

export const lasts = [[24, '24 hours'], [72, '3 days'], [168, '7 days'], [336, '14 days'], [720, '30 days']];
export const lastsText = (h) => lasts.find((x) => x[0] === h)?.[1] ?? (h % 24 ? `${h} hours` : `${h / 24} days`);

// How an address counts as verified in Pocket ID (internal/proxy: VerifyHow).
export const verifyHow = 'In Pocket ID’s email settings, set Email verification to Optional (it’s off by default). Then, under Users, open the person and tick Email address is verified.';

// unverified: the people a rule may let in whose address Pocket ID doesn't
// have as verified; oauth2-proxy refuses them.
export const unverified = (people, r) => people.filter((p) => !p.verified && (r.anyone || r.groups.length > 0 || r.people.includes(p.email)));
