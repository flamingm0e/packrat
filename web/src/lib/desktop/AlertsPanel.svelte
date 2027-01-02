<script>
	// The bell on the desktop's top bar: the most recent notifications,
	// newest first, this NAS's and every linked system's (owner, 2026-12-14),
	// each with its system. Open ones can be dismissed here (not on a
	// watch-only link); a click opens the alert in that system's
	// Notifications window.
	import { api } from '../api.js';
	import { superseded, visiblePoll } from '../poll.js';

	// links: the linked systems answering now; host: this NAS's name
	let { onopen = () => {}, onchange = () => {}, links = [], host = '' } = $props();
	let list = $state(null), err = $state(''), busy = $state(''), down = $state([]);

	async function load(signal) {
		const tag = (sys, color, access) => (a) => ({ ...a, sys, color, access, key: `${sys}:${a.id}` });
		const own = api.alerts(15, 0, signal).then((r) => (r.alerts ?? []).map(tag('', 1, 'full')));
		const theirs = links.map((l) => api.alertsOn(l.name, 15, signal).then((r) => (r.alerts ?? []).map(tag(l.name, l.color, l.access))).catch(() => { throw l.name; }));
		const got = await Promise.allSettled([own, ...theirs]);
		if (superseded(signal)) return;
		if (got[0].status === 'rejected') { err = got[0].reason?.message ?? String(got[0].reason); return; }
		err = '';
		down = got.slice(1).filter((g) => g.status === 'rejected').map((g) => g.reason);
		list = got.filter((g) => g.status === 'fulfilled').flatMap((g) => g.value).sort((a, b) => new Date(b.opened) - new Date(a.opened)).slice(0, 15 + 5 * links.length);
	}
	// names: the desktop makes new link objects with each refresh
	const asked = $derived(links.map((l) => l.name).join());
	$effect(() => { asked; return visiblePoll(load, 15000); });

	const open = $derived((list ?? []).filter((a) => a.state === 'open' && !a.dismissed));
	const cls = (a) => (a.state === 'resolved' ? 'ok' : a.level === 'critical' ? 'err' : a.level === 'warning' ? 'warn' : 'info');
	const LVL = { critical: 'Critical', warning: 'Warning', info: 'Info' };
	function ago(t) {
		const s = Math.max(0, (Date.now() - new Date(t)) / 1000);
		if (s < 60) return 'just now';
		if (s < 3600) return `${Math.floor(s / 60)} min ago`;
		if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
		if (s < 7 * 86400) return `${Math.floor(s / 86400)} d ago`;
		return new Date(t).toLocaleDateString([], { month: 'short', day: 'numeric' });
	}
	const canDismiss = (a) => a.access !== 'watch';
	const dismissOne = (a) => (a.sys ? api.dismissAlertOn(a.sys, a.id) : api.dismissAlert(a.id));
	async function dismiss(a) {
		busy = a.key;
		try { await dismissOne(a); await load(); onchange(); } catch (e) { err = e.message; } finally { busy = ''; }
	}
	async function dismissAll() {
		for (const a of open.filter(canDismiss)) await dismissOne(a).catch(() => {});
		await load();
		onchange();
	}
</script>

<div class="panel" role="dialog" aria-label="Recent notifications">
	<div class="ph">
		<h2>Notifications</h2>
		<span class="small muted">{open.length ? `${open.length} open` : 'Nothing open'}</span>
		<span class="spacer"></span>
		{#if open.filter(canDismiss).length > 1}<button class="link small" onclick={dismissAll}>Dismiss all</button>{/if}
	</div>
	<div class="items">
		{#if err}<p class="small muted pad">Can't load notifications: {err}</p>{/if}
		{#if down.length}<p class="small muted pad">Not answering: {down.join(', ')}.</p>{/if}
		{#if !list && !err}<p class="small muted pad">Loading…</p>{/if}
		{#if list && !list.length}<p class="small muted pad">No notifications yet. Packrat sends one when a pool, disk, job or update needs you.</p>{/if}
		{#each list ?? [] as a (a.key)}
			<div class="it" class:unread={a.state === 'open' && !a.dismissed}>
				<span class="dot {cls(a)}" aria-hidden="true"></span>
				<button class="body" onclick={() => onopen(`/notifications?show=alert:${a.id}`, a.sys)}>
					<span class="t">{a.state === 'resolved' ? 'Resolved: ' : ''}{a.title}</span>
					{#if a.detail}<span class="d small muted">{a.detail}</span>{/if}
					<span class="m small muted">{#if links.length}<span class="sy"><span class="sc" style="background: var(--sys{a.color})" aria-hidden="true"></span><span class="mono">{a.sys || host}</span></span> · {/if}{LVL[a.level] ?? a.level} · {ago(a.opened)}{a.state === 'open' ? (a.dismissed ? ' · dismissed' : ' · open') : ''}</span>
				</button>
				{#if a.state === 'open' && !a.dismissed && canDismiss(a)}
					<button class="x" aria-label="Dismiss {a.title}" title="Dismiss" disabled={busy === a.key} onclick={() => dismiss(a)}>
						<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><path d="M5 12l5 5L20 7" /></svg>
					</button>
				{/if}
			</div>
		{/each}
	</div>
	<div class="pf">
		<button class="link small" onclick={() => onopen('/notifications?show=history')}>Show all</button>
		<span class="spacer"></span>
		<button class="link small" onclick={() => onopen('/notifications')}>Notification settings</button>
	</div>
</div>

<style>
	/* beside the rail's bell, growing upward from it (the bell sits near the foot of the rail) */
	.panel { position: absolute; left: 0; bottom: 0; width: 380px; max-height: min(560px, calc(100vh - 220px)); display: flex; flex-direction: column; border-radius: 12px; background: var(--popover); border: 1px solid var(--bd); box-shadow: var(--popover-shadow); z-index: 6000; overflow: hidden; }
	.ph, .pf { display: flex; align-items: center; gap: 10px; padding: 12px 14px; flex: none; }
	.ph { border-bottom: 1px solid var(--bd); }
	.pf { border-top: 1px solid var(--bd); padding: 8px 14px; }
	.ph h2 { font-size: 15px; }
	.items { overflow: auto; padding: 6px; display: flex; flex-direction: column; gap: 2px; }
	.pad { padding: 10px; margin: 0; }
	.sy { display: inline-flex; align-items: center; gap: 4px; }
	.sc { width: 8px; height: 8px; border-radius: 2px; }
	.it { display: flex; align-items: flex-start; gap: 10px; padding: 8px 6px 8px 10px; border-radius: 8px; }
	.it:hover { background: var(--sb); }
	.it.unread { background: var(--sf); }
	.dot { width: 8px; height: 8px; border-radius: 50%; margin-top: 6px; flex: none; }
	.dot.ok { background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.dot.err { background: var(--er); }
	.dot.info { background: var(--ac); }
	.body { all: unset; flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; cursor: pointer; }
	.body:focus-visible { outline: 2px solid var(--ac); border-radius: 4px; }
	.t { font-weight: 600; font-size: 13px; }
	.it:not(.unread) .t { font-weight: 500; color: var(--t2); }
	.d { display: -webkit-box; -webkit-line-clamp: 2; line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
	.x { flex: none; width: 28px; height: 28px; display: grid; place-items: center; border: 1px solid var(--bd); border-radius: 6px; background: var(--sf); color: var(--tx); cursor: pointer; }
	.link { border: 0; background: none; color: var(--ac); font: inherit; font-weight: 600; cursor: pointer; padding: 4px 0; }
	.link:hover { text-decoration: underline; }
</style>
