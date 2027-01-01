// The enclosure's known cases (owner, 2026-12-18): a layout that says
// which case it is (model) is drawn as that case when the case has a
// drawing, each disk in its real bay; any other layout is a grid of bays.

// sameBays: two layouts with the same groups, each with as many slots.
export function sameBays(a, b) {
	const ga = a?.groups ?? [], gb = b?.groups ?? [];
	return ga.length > 0 && ga.length === gb.length && ga.every((g, i) => (g.slots?.length ?? 0) === (gb[i].slots?.length ?? 0));
}

// caseOf: the known case a layout is, or null: its model, when the layout
// still has that case's bays.
export function caseOf(enc, models) {
	const m = enc?.model ? (models ?? []).find((x) => x.id === enc.model) : null;
	return m && sameBays(enc, m.enclosure) ? m : null;
}

// drawingOf: the case to draw a layout as, or null for the grid: the
// layout's case, when it has a drawing with a rectangle for every bay it
// shows.
export function drawingOf(enc, models) {
	const m = caseOf(enc, models), d = m?.drawing;
	if (!d || !(d.width > 0) || !(d.height > 0) || d.bays?.length !== enc.groups.length) return null;
	const fits = d.bays.every((rects, i) => rects.length === 0 || rects.length === enc.groups[i].slots.length);
	return fits && d.bays.some((rects) => rects.length) ? m : null;
}

// casesFor: the cases a layout could be, by its bays (the editor offers
// them, so a layout made before cases were drawn can become one).
export function casesFor(enc, models) {
	return (models ?? []).filter((m) => sameBays(enc, m.enclosure));
}

// toCheck: how many of a layout's bays need a look: the disk laid out there
// is missing, on watch or failing. Bays a drawing doesn't show count too.
export function toCheck(enc, byId) {
	return (enc?.groups ?? []).flatMap((g) => g.slots).filter((s) => s.disk && (!byId[s.disk] || ['watch', 'failing'].includes(byId[s.disk].smart?.health))).length;
}

// vendorsOf: the makers of the known cases, each once, in name order.
export function vendorsOf(models) {
	return [...new Set((models ?? []).map((m) => m.maker))].sort((a, b) => a.localeCompare(b, undefined, { sensitivity: 'base' }));
}

// place: a rectangle of a drawing (millimeters) as CSS, in percent of the
// case.
export function place(r, d) {
	const p = (v, of) => `${Math.round((v / of) * 10000) / 100}%`;
	return `left: ${p(r.x, d.width)}; top: ${p(r.y, d.height)}; width: ${p(r.w, d.width)}; height: ${p(r.h, d.height)}`;
}

// seenFrom: a drawing's view in words: "seen from the front", "seen from
// above" (a case whose drives go in from the top).
export function seenFrom(view) {
	return view === 'top' ? 'seen from above' : `seen from the ${view}`;
}

// hasFeet: whether a drawing stands on feet: a case seen from the front,
// but not a 19-inch chassis (a known case with ears), which sits in a rack.
// A 10-inch rack you build has rails and no id, and stands.
export function hasFeet(model) {
	const d = model?.drawing;
	return d?.view === 'front' && !(model.id && d.parts?.some((p) => p.kind === 'rail'));
}

// bayNumber: what a bay shows in a drawing: "Bay 12" is 12 (a standing
// bay is narrow); any other label is shown whole, so "SSD 1" isn't taken
// for bay 1.
export function bayNumber(label) {
	const l = (label ?? '').trim();
	return /^bay\s*(\d+)$/i.exec(l)?.[1] ?? l;
}

// A 10-inch rack you build (owner, 2026-12-19; design:
// canvas/enclosure-rack): the server lays it out (POST
// /api/v1/enclosure/rack) and draws it; GET /api/v1/enclosure gives a
// saved rack's drawing.

// rackCase: a saved rack as a case to draw, or null.
export function rackCase(enc, drawing) {
	if (!enc?.rack || !drawing?.bays || drawing.bays.length !== enc.groups.length) return null;
	return drawing.bays.every((rects, i) => rects.length === enc.groups[i].slots.length) ? { maker: '', name: enc.name, drawing } : null;
}

// rackBays: how many bays a module of a rack has, from the catalog
// (rack_modules of GET /api/v1/enclosure/models).
export function rackBays(m, kinds) {
	const k = (kinds ?? []).find((x) => x.id === m.kind);
	if (!k) return 0;
	if (k.custom) return (m.groups ?? []).reduce((n, g) => n + (Number(g.bays) || 0), 0);
	return m.bays || k.bays;
}

// rackUnits: how many U a module takes.
export function rackUnits(m, kinds) {
	const k = (kinds ?? []).find((x) => x.id === m.kind);
	return k?.custom ? Number(m.units) || 1 : (k?.units ?? 1);
}

// rackOnly: a rack as the API takes it: the builder's own keys (each
// module's disks, its key) left out, numbers as numbers.
export function rackOnly(rack) {
	return {
		units: Number(rack.units),
		modules: rack.modules.map((m) => ({
			kind: m.kind,
			...(m.text ? { text: m.text } : {}),
			...(m.mirror ? { mirror: true } : {}),
			...(m.bays ? { bays: Number(m.bays) } : {}),
			...(m.kind === 'custom' ? { units: Number(m.units) || 1, groups: (m.groups ?? []).map((g) => ({ bays: Number(g.bays) || 0, size: g.size, ...(g.standing ? { standing: true } : {}), rows: Number(g.rows) || 1 })) } : {})
		}))
	};
}

// rackGroups: a rack's laid-out groups (POST /api/v1/enclosure/rack) with
// each bay's disk from the builder's modules: the modules with bays, in
// order, are the groups.
export function rackGroups(rack, kinds, groups) {
	if (!groups?.length) return [];
	const withBays = rack.modules.filter((m) => rackBays(m, kinds) > 0);
	return (groups ?? []).map((g, gi) => ({ ...g, slots: g.slots.map((s, si) => ({ ...s, disk: withBays[gi]?.disks?.[si] ?? '' })) }));
}

// rackDraft: a saved rack as the builder's: each module with bays holds
// its group's disks. It needs every module's definition (#383): without
// one, it can't tell which group is the module's, so it refuses rather
// than drop the disks.
export function rackDraft(enc, kinds) {
	const missing = enc.rack.modules.filter((m) => !(kinds ?? []).some((k) => k.id === m.kind));
	if (missing.length) throw new Error(`the rack modules ${missing.map((m) => m.kind).join(', ')} aren't known yet: try again`);
	let gi = 0;
	return {
		units: enc.rack.units,
		modules: enc.rack.modules.map((m, i) => ({
			...JSON.parse(JSON.stringify(m)),
			key: i + 1,
			disks: rackBays(m, kinds) > 0 ? (enc.groups[gi++]?.slots ?? []).map((s) => s.disk) : []
		}))
	};
}
