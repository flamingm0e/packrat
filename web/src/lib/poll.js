import { untrack } from 'svelte';

// poll runs fn now, then again delay() ms after each run finishes. Call it
// from an $effect and return what it returns: it stops when the effect
// ends. delay is read untracked, as is everything fn reads: otherwise the
// effect re-runs, and fetches again at once, every time fn changes the
// state it chooses the delay by, which polled the System page in a tight
// loop (#181).
export function poll(fn, delay) {
	let t, live = true;
	const step = async () => {
		await fn();
		if (live) t = setTimeout(step, untrack(delay));
	};
	untrack(step);
	return () => {
		live = false;
		clearTimeout(t);
	};
}
