import { hidden, poll } from './poll.js';

// watchJob follows a job until it ends: read(id, signal) every 3 seconds,
// each answer given to show. A failed read is tried again. Call it from an
// $effect and return what it returns, so leaving the page stops it (#494).
export function watchJob(id, read, show, ms = 3000) {
	let stopped = false;
	const end = poll(async (signal) => {
		let j;
		try { j = await read(id, signal); } catch { return; }
		if (stopped) return;
		show(j);
		if (j.state !== 'waiting' && j.state !== 'running') stop();
	}, () => ms, hidden);
	const stop = () => { stopped = true; end(); };
	return stop;
}
