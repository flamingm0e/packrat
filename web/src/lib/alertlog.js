// Alerts from the system's log (Phase 23): what the Notifications page says
// about them, and their lines.

export const LEAD = {
	log_disk: "The kernel couldn't read, write or reach this disk. One bad moment can be a loose cable; errors that keep coming mean the disk is failing.",
	log_filesystem: 'A filesystem reported damage, or stopped accepting changes to protect what it holds. Back up what you can still read before you repair it.',
	log_memory: 'The system, or a limit set on a container or service, ran out of memory, so the kernel ended a program to free some.',
	log_service: 'systemd reports that this service failed. The alert ends by itself when the service runs again.',
};

/** One from log lines ends when it's dismissed; a failed service's when it runs again. */
export const endsAtOnce = (a) => !!a.log && a.event !== 'log_service';

const FIRST = 2; // the lines before the gap, as packratd keeps them

/** The lines as text, oldest first, with how many were left out between them. */
export function logRows(log, time) {
	const rows = (log.lines ?? []).map((l) => `${time(l.time)} ${l.program || l.service}: ${l.message}`);
	if (log.dropped) rows.splice(FIRST, 0, `   … ${log.dropped} more`);
	return rows;
}
