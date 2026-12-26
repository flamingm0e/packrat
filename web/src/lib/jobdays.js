// The Jobs page's history by day. packratd sends it by when jobs finished,
// but a row shows when it started: a job that ran past midnight lies
// between jobs of the next day. Sorted by start, each day comes up once (a
// day listed twice is a duplicate key, which stops the whole page).
export function byDay(jobs, label) {
	const at = (j) => j.started ?? j.due;
	const out = [];
	for (const j of [...jobs].sort((a, b) => new Date(at(b)) - new Date(at(a)))) {
		const l = label(at(j));
		if (out.at(-1)?.label !== l) out.push({ label: l, items: [] });
		out.at(-1).items.push(j);
	}
	return out;
}
