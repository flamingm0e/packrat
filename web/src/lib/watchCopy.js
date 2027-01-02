import { poll } from './poll.js';

// Only the step drives the component effect. Read the changing job inside
// poll's untracked callback so each response cannot start another timer.
export function watchCopy(copy, read) {
	let stopped = false;
	const stop = poll(async (signal) => {
		try {
			const job = await read(copy.job.id, signal);
			if (stopped || copy.step !== 'copying') return;
			copy.job = job;
			copy.error = '';
			if (job.state !== 'waiting' && job.state !== 'running') {
				copy.step = 'done';
				stop();
			}
		} catch (e) {
			if (!stopped) copy.error = e.message;
		}
	}, () => 2000);
	return () => { stopped = true; stop(); };
}
