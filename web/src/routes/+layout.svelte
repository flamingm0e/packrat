<script>
	import '@fontsource/inter/latin-400.css';
	import '@fontsource/inter/latin-500.css';
	import '@fontsource/inter/latin-600.css';
	import '@fontsource/inter/latin-700.css';
	import '@fontsource/inter/latin-800.css';
	import '@fontsource/jetbrains-mono/latin-400.css';
	import '@fontsource/jetbrains-mono/latin-500.css';
	// the other font pairs (System › Appearance): a browser downloads a
	// font only when the page uses it
	import '@fontsource/ibm-plex-sans/latin-400.css';
	import '@fontsource/ibm-plex-sans/latin-500.css';
	import '@fontsource/ibm-plex-sans/latin-600.css';
	import '@fontsource/ibm-plex-sans/latin-700.css';
	import '@fontsource/ibm-plex-mono/latin-400.css';
	import '@fontsource/ibm-plex-mono/latin-500.css';
	import '@fontsource/atkinson-hyperlegible/latin-400.css';
	import '@fontsource/atkinson-hyperlegible/latin-700.css';
	import '@fontsource/source-sans-3/latin-400.css';
	import '@fontsource/source-sans-3/latin-500.css';
	import '@fontsource/source-sans-3/latin-600.css';
	import '@fontsource/source-sans-3/latin-700.css';
	import '@fontsource/source-code-pro/latin-400.css';
	import '@fontsource/source-code-pro/latin-500.css';
	import '../app.css';
	import { setContext } from 'svelte';
	import { page } from '$app/state';
	import { afterNavigate, beforeNavigate, goto } from '$app/navigation';
	import Nav from '#lib/Nav.svelte';
	import TopBar from '#lib/TopBar.svelte';
	import { api, linked } from '#lib/api.js';
	import { visiblePoll } from '#lib/poll.js';
	import Modal from '#lib/Modal.svelte';
	import { applyDefault, applyFonts } from '#lib/theme.js';
	import { tabTitle } from '#lib/title.js';
	import { loginHref } from '#lib/signin.js';

	let { children } = $props();
	let auth = $state(null);
	let status = $state(null);
	let alerts = $state(0), jobsNow = $state(0);
	let dialog = $state(false), typed = $state(''), modeError = $state(''), switching = $state(false);
	let menu = $state(false); // phone slide-out menu
	// Change your password (owner, 2026-12-11)
	let pw = $state(false), pwCur = $state(''), pwNew = $state(''), pwNew2 = $state(''), pwErr = $state(''), pwWrong = $state(false), pwBusy = $state(false), pwDone = $state(null);
	function openPassword() {
		menu = false;
		pwCur = pwNew = pwNew2 = pwErr = '';
		pwWrong = false;
		pwDone = null;
		pw = true;
	}
	async function changePassword(e) {
		e.preventDefault();
		pwErr = '';
		pwWrong = false;
		if (pwNew.length < 8) return (pwErr = 'The new password needs at least 8 characters.');
		if (pwNew !== pwNew2) return (pwErr = "The new passwords don't match.");
		pwBusy = true;
		try {
			pwDone = await api.mePassword(pwCur, pwNew);
		} catch (err) {
			if (err.code === 'bad_reauth') pwWrong = true;
			else pwErr = err.message;
		} finally {
			pwBusy = false;
		}
	}
	const sessions = (n) => (n === 1 ? 'Your other session was' : `Your ${n} other sessions were`);

	// Login and first-run setup are full-screen, without the menu.
	const isLogin = $derived(page.url.pathname.startsWith('/login') || page.url.pathname.startsWith('/setup') || page.url.pathname.startsWith('/network/confirm'));
	// The tab title for every page (login and setup set their own): without
	// it the browser kept the last page's, e.g. "Log in" after logging in.
	const TITLES = [['/storage/maintenance', 'Maintenance'], ['/storage/import', 'Import or adopt'], ['/storage/new', 'New pool'], ['/monitor', 'System monitor'], ['/storage/add', 'Add a disk'], ['/storage/replace', 'Replace a disk'], ['/storage/remove', 'Remove a disk'], ['/jobs', 'Jobs'], ['/storage/datasets/', 'Datasets'], ['/storage/subvolumes/', 'Subvolumes'], ['/storage/disks/', 'Disk'],
		['/storage', 'Storage'], ['/shares/new', 'New share'], ['/shares/adopt', 'Adopt shares'], ['/shares', 'Shares'], ['/backups', 'Backups'], ['/sync', 'Sync jobs'],
		['/files', 'Files'], ['/docker/logs', 'Container logs'], ['/docker', 'Docker'], ['/users', 'Users'], ['/network', 'Network'], ['/notifications', 'Notifications'], ['/system/logs', 'Logs'], ['/system', 'System']];
	const title = $derived.by(() => {
		const p = page.url.pathname;
		if (p === '/') return 'Overview';
		const hit = TITLES.find(([k]) => p === k || p.startsWith(k.endsWith('/') ? k : k + '/'));
		if (!hit) return 'Packrat';
		const rest = hit[0].endsWith('/') ? decodeURIComponent(p.slice(hit[0].length).split('/')[0]) : '';
		return rest ? `${hit[1]} · ${rest}` : hit[1];
	});
	const readOnly = $derived(auth?.mode === 'read-only');
	// The desktop (owner, 2026-12-14): /desktop is full-screen, and every screen it
	// opens in a window is this app in a frame, shown without the menu.
	const isDesktop = $derived(page.url.pathname.startsWith('/desktop'));
	const embedded = window.self !== window.top;
	// In a desktop window the page is see-through, so the window's glass shows (app.css).
	if (embedded) document.documentElement.dataset.framed = '';
	// In a desktop window, a page that goes to another app's screen by itself
	// (goto) opens that app's window, as a link does (#389).
	beforeNavigate((n) => {
		if (embedded && n.type === 'goto' && n.to && window.packratElsewhere?.(n.to.url.pathname + n.to.url.search + n.to.url.hash)) n.cancel();
	});
	// In a desktop window, the screen that opens fades in (owner,
	// 2026-12-23). A new address on the same screen (a tab, a filter) doesn't.
	let framedMain = $state();
	afterNavigate((n) => {
		if (!embedded || !framedMain || n.from?.url.pathname === n.to?.url.pathname || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
		framedMain.animate([{ opacity: 0, transform: 'translateY(8px)' }, { opacity: 1, transform: 'none' }], { duration: 200, easing: 'ease-out' });
	});
	// A theme picked in one frame (the desktop or a window) reaches the others.
	$effect(() => {
		const on = (e) => { if (e.key === 'packrat-theme' && e.newValue) { document.documentElement.dataset.theme = e.newValue; } };
		window.addEventListener('storage', on);
		return () => window.removeEventListener('storage', on);
	});

	// The Packrat version these pages came with. When packratd reports
	// another (a release installed from System, pkr or another tab), reload:
	// the pages come with packratd, and the loaded ones are the old version's.
	let loadedVersion = '';
	function checkVersion(v) {
		if (!v) return;
		if (!loadedVersion) loadedVersion = v;
		else if (v !== loadedVersion) location.reload();
	}

	function updateAlerts(pools, disks) {
		alerts = pools.filter((x) => x.imported && x.health !== 'healthy').length + disks.filter((x) => ['watch', 'failing'].includes(x.smart?.health)).length;
	}
	setContext('overviewAlerts', (pools, disks) => {
		if (!embedded && page.url.pathname === '/') updateAlerts(pools, disks);
	});

	async function refresh(signal) {
		if (isLogin) return;
		try {
			auth = await api.authState(signal);
			applyDefault(auth.theme);
			applyFonts(auth.fonts);
			if (auth.setup === 'code') return goto('/setup');
			if (!auth.user) return goto(loginHref(page.url.pathname + page.url.search));
			if (auth.setup === 'wizard') return goto('/setup');
			// a share user reaches Files (owner, 2026-12-06) and
			// their desktop (owner, 2026-12-14)
			if (auth.role === 'user') {
				status = { hostname: auth.hostname };
				if (!page.url.pathname.startsWith('/files') && !page.url.pathname.startsWith('/desktop')) return goto('/files');
				return;
			}
			status = await api.status(signal);
			checkVersion(status.version);
			// Only the full navigation renders badges. Overview already
			// fetches both lists and reports them through the context.
			if (embedded || isDesktop) return;
			if (page.url.pathname !== '/') {
				const [p, d] = await Promise.all([api.pools(signal), api.disks(signal)]);
				updateAlerts(p.pools, d.disks);
			}
			jobsNow = (await api.jobCounts(signal).catch(() => ({ counts: {} }))).counts.all ?? 0;
		} catch {
			/* the page shows its own error */
		}
	}
	$effect(() => {
		page.url.pathname;
		// a hidden tab asks for nothing; shown again, it looks at once: the
		// session may have ended, or Packrat been updated
		return visiblePoll(refresh, 30000);
	});

	async function logout() {
		try { await api.logout(); } finally { goto('/login'); }
	}

	function openDialog() { typed = ''; modeError = ''; dialog = true; }
	async function switchToManaging() {
		switching = true;
		modeError = '';
		try {
			const r = await api.setMode('managing', 'MANAGE');
			auth = { ...auth, mode: r.mode };
			dialog = false;
			// Pages that enable buttons by mode listen for this.
			window.dispatchEvent(new CustomEvent('packrat:mode', { detail: r.mode }));
		} catch (e) {
			modeError = e.message;
		} finally {
			switching = false;
		}
	}
	function onKey(e) {
		if (e.key !== 'Escape') return;
		if (dialog) dialog = false;
		else if (menu) menu = false;
	}
</script>

<svelte:window onkeydown={onKey} />

{#if !embedded && !isDesktop}<div class="glows" aria-hidden="true"><i></i><i></i><i></i></div>{/if}

<svelte:head>{#if !isLogin && !embedded}<title>{tabTitle(auth?.hostname, title)}</title>{/if}<meta name="apple-mobile-web-app-title" content={(auth?.hostname ?? '').split('.')[0] || 'Packrat'} /></svelte:head>

{#if isLogin || isDesktop}
	{@render children()}
{:else if embedded}
	<main class="framed" bind:this={framedMain}>
		{#if linked?.access === 'watch'}
			<div class="ro" role="status"><span><strong>Watch only.</strong> This link can't change {linked.name}: it refuses changes from here.</span></div>
		{/if}
		{#if readOnly}
			<div class="ro" role="status"><span class="ro-long"><strong>Read-only mode.</strong> Packrat is watching {auth.hostname} but won't change anything.</span>{#if linked?.access !== 'watch'}<button onclick={openDialog}>Switch to managing…</button>{/if}</div>
		{/if}
		{@render children()}
	</main>
{:else}
	<div class="shell">
		<aside class="desk"><Nav {status} {alerts} jobs={jobsNow} user={auth?.user} role={auth?.role} onlogout={logout} onpassword={openPassword} /></aside>
		<div class="phone-bar"><TopBar {status} {alerts} onmenu={() => (menu = true)} /></div>
		{#if menu}
			<div class="scrim" role="presentation" onclick={() => (menu = false)}></div>
			<aside class="drawer"><Nav {status} {alerts} jobs={jobsNow} user={auth?.user} role={auth?.role} onlogout={logout} onpassword={openPassword} drawer onclose={() => (menu = false)} /></aside>
		{/if}
		<main>
			{#if readOnly}
				<div class="ro" role="status">
					<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" style="flex: none"><path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12z" /><circle cx="12" cy="12" r="3" /></svg>
					<span class="ro-long"><strong>Read-only mode.</strong> Packrat is watching {auth.hostname} but won't change anything: no imports, no scheduled maintenance, no config files written.</span>
					<span class="ro-short"><strong>Read-only mode</strong></span>
					<button onclick={openDialog}><span class="ro-long">Switch to managing…</span><span class="ro-short">Manage…</span></button>
				</div>
			{/if}
			{@render children()}
		</main>
	</div>
{/if}
{#if !isLogin && !isDesktop}
	<Modal bind:open={pw} labelledby="pw-h">
		{#if pw && auth}
		<div class="dialog">
			{#if !pwDone}
			<form onsubmit={changePassword}>
				<h2 id="pw-h">Change your password</h2>
				<p class="muted small" style="margin-top: 0">{auth.role === 'user' ? 'This is your SMB password too: it signs you in to the shares and to Packrat, so it changes for both.' : `For signing in to Packrat as ${auth.user}.`}</p>
				<label>Current password
					<!-- svelte-ignore a11y_autofocus -->
					<input type="password" bind:value={pwCur} autocomplete="current-password" required autofocus aria-invalid={pwWrong} />
				</label>
				{#if pwWrong}<p class="note err" role="alert" style="margin: 0">That isn't your current password. After several wrong tries, Packrat makes you wait a moment, as at login.</p>{/if}
				<label>New password
					<input type="password" bind:value={pwNew} autocomplete="new-password" minlength="8" required aria-describedby="pw-hint" />
					<span id="pw-hint" class="small muted">At least 8 characters.</span>
				</label>
				<label>New password again
					<input type="password" bind:value={pwNew2} autocomplete="new-password" minlength="8" required />
				</label>
				<div class="note small">Your other sessions are logged out. You stay logged in here.{#if auth.role === 'user'} Computers that saved your old password for the shares ask for the new one.{/if}</div>
				{#if pwErr}<div class="banner err" role="alert">{pwErr}</div>{/if}
				<div class="actions">
					<button type="button" class="btn" onclick={() => (pw = false)}>Cancel</button>
					<button class="primary" disabled={pwBusy}>{pwBusy ? 'Changing…' : 'Change password'}</button>
				</div>
				<p class="mono small muted">On the NAS: pkr {auth.role === 'user' ? 'user' : 'admin'} passwd {auth.user}</p>
			</form>
			{:else}
				<h2 id="pw-h">Password changed</h2>
				<p>{auth.role === 'user' ? 'Use it for the shares and for Packrat from now on.' : 'You are still logged in here.'} {pwDone.ended ? `${sessions(pwDone.ended)} logged out.` : ''}</p>
				<div class="actions"><button class="primary" onclick={() => (pw = false)}>Done</button></div>
			{/if}
		</div>
		{/if}
	</Modal>

	<Modal bind:open={dialog} labelledby="mm-h">
		{#if dialog && auth}
		<div class="dialog">
			<h2 id="mm-h">Switch to managing?</h2>
				<p>Packrat will be able to change {auth.hostname}:</p>
				<ul>
					<li>import pools and arrays you choose</li>
					<li>run scheduled scrubs, syncs and SMART tests</li>
					<li>write config files (smb.conf, exports, snapraid.conf)</li>
					<li>take over existing cron jobs and timers you approve</li>
				</ul>
				<p class="muted small">Every change still shows its commands first. You can switch back any time with <span class="mono">pkr mode read-only</span>.</p>
				{#if modeError}<div class="banner err" role="alert">{modeError}</div>{/if}
				<label>Type MANAGE to confirm
					<!-- svelte-ignore a11y_autofocus -->
					<input class="mono" bind:value={typed} autocomplete="off" autofocus />
				</label>
				<div class="actions">
					<button class="btn" onclick={() => (dialog = false)}>Cancel</button>
					<button class="primary" disabled={typed !== 'MANAGE' || switching} onclick={switchToManaging}>{switching ? 'Switching…' : 'Switch to managing'}</button>
				</div>
		</div>
		{/if}
	</Modal>
{/if}

<style>
	.shell { position: relative; z-index: 1; min-height: 100vh; display: flex; }
	.desk { flex: 0 0 232px; position: sticky; top: 0; height: 100vh; overflow-y: auto; display: flex; background: var(--sf); border-right: 1px solid var(--bd); -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); }
	main { flex: 1 1 auto; min-width: 0; }
	.framed { position: relative; z-index: 1; }
	.phone-bar, .ro-short { display: none; }
	.ro-long { flex: 1; min-width: 240px; }
	.ro { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; margin: 20px 32px 0; padding: 12px 16px; border-radius: 10px; background: var(--as); color: var(--at); border: 1px solid var(--ac); }
	.ro button .ro-long { flex: none; min-width: 0; }
	.scrim { position: fixed; inset: 0; z-index: 30; background: var(--drawer-scrim); }
	.drawer { position: fixed; top: 0; bottom: 0; left: 0; z-index: 31; width: min(304px, 86vw); overflow-y: auto; display: flex; background: var(--popover); border-right: 1px solid var(--bd); box-shadow: var(--drawer-shadow); }

	/* Phone layout (approved phone design): top bar + slide-out menu. */
	@media (max-width: 760px) {
		.shell { flex-direction: column; }
		.desk { display: none; }
		.phone-bar { display: block; position: sticky; top: 0; z-index: 15; }
		.ro { margin: 14px 16px 0; padding: 10px 12px; gap: 10px; font-size: 13px; }
		.ro .ro-long { display: none; }
		.ro .ro-short { display: inline; flex: 1; }
		.ro button { min-height: 36px; padding: 0 12px; }
	}
	.ro strong { font-weight: 600; }
	.ro button { min-height: 36px; padding: 0 14px; border-radius: 8px; border: 1px solid var(--ac); background: var(--sf); color: var(--at); font: inherit; font-weight: 600; cursor: pointer; }
	.dialog { width: min(460px, calc(100vw - 32px)); box-sizing: border-box; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); border-radius: 14px; padding: 24px; display: flex; flex-direction: column; gap: 14px; box-shadow: var(--dialog-shadow); }
	.dialog h2 { font-size: 20px; font-weight: 700; }
	.dialog form { display: flex; flex-direction: column; gap: 14px; }
	.dialog p { margin: 0; color: var(--t2); line-height: 1.5; }
	.dialog ul { margin: 0; padding-left: 20px; color: var(--t2); line-height: 1.6; }
	.dialog label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.dialog input { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 15px; letter-spacing: 0.08em; }
	.actions { display: flex; justify-content: flex-end; gap: 8px; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; font: inherit; font-weight: 600; background: var(--ac); color: var(--on); cursor: pointer; }
	.primary:disabled { background: var(--sb); color: var(--mu); cursor: not-allowed; }
	/* After the base dialog rules so they win: full-screen dialogs on phones. */
	@media (max-width: 760px) {
		.dialog { width: 100vw; min-height: 100vh; border-radius: 0; justify-content: center; }
	}
</style>
