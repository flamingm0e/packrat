import { untrack } from 'svelte';

// poll runs fn now, then again delay() ms after each run finishes. Call it
// from an $effect and return what it returns: it stops when the effect
// ends. delay is read untracked, as is everything fn reads: otherwise the
// effect re-runs, and fetches again at once, every time fn changes the
// state it chooses the delay by, which polled the System page in a tight
// loop (#181). While paused() is true nothing runs; it looks again every
// second, so it carries on soon after.
export function poll(fn, delay, paused = () => false) {
	let t, live = true;
	const step = async () => {
		if (!paused()) await fn();
		if (live) t = setTimeout(step, untrack(() => (paused() ? 1000 : delay())));
	};
	untrack(step);
	return () => {
		live = false;
		clearTimeout(t);
	};
}

// inTurn runs run(key) for each key, at most lanes at a time and gap ms
// apart, so a page that reads many things doesn't load every processor
// core at once. When stop() turns true, the keys left are skipped.
export async function inTurn(keys, run, { lanes = 1, gap = 0, stop = () => false } = {}) {
	const left = [...keys];
	const lane = async () => {
		while (left.length && !stop()) {
			await run(left.shift());
			if (gap && left.length) await new Promise((r) => setTimeout(r, gap));
		}
	};
	await Promise.all(Array.from({ length: Math.min(lanes, left.length) }, lane));
}
