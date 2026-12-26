<script>
	import { page } from '$app/state';
	import Mark from './Mark.svelte';
	import { themes, currentTheme, setTheme, swatch } from './theme.js';
	import { guideFor } from './guide.js';

	// `drawer` = shown as the phone slide-out menu (adds a close button).
	// role "user": a share user, who sees only Files (owner, 2026-12-06)
	// jobs: how many jobs run or wait (the Jobs item's badge)
	// onpassword: opens Change your password (owner, 2026-12-11)
	let { status = null, alerts = 0, jobs = 0, user = '', role = 'admin', onlogout = () => {}, onpassword = () => {}, drawer = false, onclose = () => {} } = $props();
	let theme = $state(currentTheme());
	let picking = $state(false);

	function pick(t) {
		setTheme(t);
		theme = t;
		picking = false;
	}
	function pickerKey(e) {
		const i = themes.findIndex((t) => t.id === theme);
		if (e.key === 'Escape') picking = false;
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			e.preventDefault();
			const next = themes[(i + (e.key === 'ArrowDown' ? 1 : themes.length - 1)) % themes.length];
			pick(next.id);
			picking = true;
		}
	}

	// The design's full navigation. Items without a path arrive in later
	// phases and are shown disabled.
	const items = [
		{ label: 'Overview', href: '/', d: 'M3 13h8V3H3zM13 21h8V11h-8zM3 21h8v-6H3zM13 9h8V3h-8z' },
		{ label: 'Storage', href: '/storage', d: 'M4 6c0-1.7 3.6-3 8-3s8 1.3 8 3-3.6 3-8 3-8-1.3-8-3zm0 0v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3' },
		{ label: 'Shares', href: '/shares', d: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z' },
		{ label: 'Files', href: '/files', d: 'M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9zM14 3v6h6M8 13h8M8 17h5' },
		{ label: 'Backups', href: '/backups', d: 'M3 12a9 9 0 1 0 3-6.7M3 4v5h5M12 7v5l3 2' },
		{ label: 'Sync jobs', href: '/sync', d: 'M4 12a8 8 0 0 1 14-5.3M20 4v5h-5M20 12a8 8 0 0 1-14 5.3M4 20v-5h5' },
		{ label: 'Docker', href: '/docker', d: 'M21 8l-9-5-9 5v8l9 5 9-5zM3 8l9 5 9-5M12 13v8' },
		{ label: 'Users', href: '/users', d: 'M16 20v-1a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v1M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM22 20v-1a4 4 0 0 0-3-3.9M16 3.1a4 4 0 0 1 0 7.8' },
		{ label: 'Network', href: '/network', d: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM3 12h18M12 3c2.5 2.5 3.8 5.5 3.8 9s-1.3 6.5-3.8 9c-2.5-2.5-3.8-5.5-3.8-9S9.5 5.5 12 3z' },
		{ label: 'Notifications', href: '/notifications', d: 'M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9M10.3 21a1.9 1.9 0 0 0 3.4 0' },
		{ label: 'Jobs', href: '/jobs', d: 'M8 6h13M8 12h13M8 18h13M3.5 6h.01M3.5 12h.01M3.5 18h.01' },
		{ label: 'System', href: '/system', d: 'M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6' },
		// preview (branch desktop-preview)
		{ label: 'Desktop', href: '/desktop', d: 'M3 5h18v11H3zM8 21h8M12 16v5' }
	];

	function current(href) {
		const p = page.url.pathname;
		return href === '/' ? p === '/' : p === href || p.startsWith(href + '/');
	}
	// short: the name that fits the button (High contrast: Contrast)
	const label = $derived.by(() => { const t = themes.find((x) => x.id === theme); return t?.short ?? t?.label ?? 'Aurora'; });
</script>

<nav class="side" class:drawer aria-label="Main">
	<div class="brand">
		<a class="home" href="/" aria-label="Packrat: go to Overview" onclick={onclose}>
			<span class="logo"><Mark /></span>
			<span class="word">Packrat</span>
		</a>
		{#if drawer}
			<button class="close" onclick={onclose} aria-label="Close menu">
				<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" /></svg>
			</button>
		{/if}
	</div>
	<div class="host">
		<span class="dot" class:warn={alerts > 0}></span>
		<span class="hostinfo">
			<span class="mono name">{status?.hostname ?? '…'}</span>
			<span class="small muted">{alerts > 0 ? `${alerts} to look at` : 'Healthy'}</span>
		</span>
	</div>
	<ul>
		{#each role === 'user' ? items.filter((i) => i.href === '/files' || i.href === '/desktop') : items as it (it.label)}
			<li>
				{#if it.href}
					<a href={it.href} aria-current={current(it.href) ? 'page' : undefined} onclick={onclose}>
						<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={it.d} /></svg>
						<span>{it.label}</span>
						{#if it.href === '/jobs' && jobs > 0}<span class="badge" aria-label="{jobs} running or waiting">{jobs}</span>{/if}
					</a>
				{:else}
					<span class="off" title="Not available yet" aria-disabled="true">
						<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={it.d} /></svg>
						<span>{it.label}</span>
					</span>
				{/if}
			</li>
		{/each}
	</ul>
	<div class="foot">
		<a class="guide" href={guideFor(page.url.pathname, status?.version)} target="_blank" rel="noopener">
			<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20V3H6.5A2.5 2.5 0 0 0 4 5.5v14zM20 17v4H6.5A2.5 2.5 0 0 1 4 18.5" /></svg>
			<span>User guide for this page</span>
		</a>
		<div class="picker">
			<button class="themebtn" aria-haspopup="listbox" aria-expanded={picking} onclick={() => (picking = !picking)} onkeydown={pickerKey}>
				<span class="sw" style={swatch(theme)}></span>
				<span class="tlabel" title="Theme: {label}">Theme: <strong>{label}</strong></span>
				<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true" style="margin-left: auto"><path d="M6 15l6-6 6 6" /></svg>
			</button>
			{#if picking}
				<ul class="list" role="listbox" aria-label="Theme">
					{#each themes as t (t.id)}
						<li role="option" aria-selected={t.id === theme} tabindex="-1" onclick={() => pick(t.id)} onkeydown={(e) => e.key === 'Enter' && pick(t.id)}>
							<span class="sw" style={swatch(t.id)}></span>
							<span style="flex: 1">{t.label}</span>
							{#if t.id === 'aurora'}<span class="small muted">default</span>{/if}
						</li>
					{/each}
				</ul>
			{/if}
		</div>
		{#if user}
			<div class="who">
				<span class="avatar" aria-hidden="true">{user[0].toUpperCase()}</span>
				<span class="whoinfo"><span class="uname">{user}</span><span class="small muted">{role === 'user' ? 'Share user' : 'Admin'}</span></span>
				<button class="out key" onclick={onpassword} aria-label="Change password" title="Change password">
					<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="8" cy="15" r="4" /><path d="M10.8 12.2 20 3M16 7l3 3M14 9l2 2" /></svg>
				</button>
				<button class="out" onclick={onlogout} aria-label="Log out" title="Log out">
					<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9" /></svg>
				</button>
			</div>
		{/if}
	</div>
</nav>

<style>
	.side { width: 100%; min-height: 100%; padding: 20px 14px; display: flex; flex-direction: column; gap: 16px; }
	.brand { display: flex; align-items: center; gap: 10px; padding: 0 8px; }
	.home { display: inline-flex; align-items: center; gap: 10px; min-height: 44px; border-radius: 10px; color: var(--tx); text-decoration: none; }
	.home:hover { text-decoration: none; }
	.logo { display: inline-flex; color: var(--tx); }
	.word { font-weight: 800; font-size: 18px; letter-spacing: -0.03em; }
	.close { margin-left: auto; width: 44px; height: 44px; border: 0; border-radius: 10px; background: transparent; color: var(--tx); display: inline-flex; align-items: center; justify-content: center; cursor: pointer; }
	.host { display: flex; align-items: center; gap: 10px; padding: 10px 12px; border-radius: 10px; background: var(--sb); }
	.hostinfo { display: flex; flex-direction: column; min-width: 0; }
	.name { font-size: 13px; font-weight: 500; overflow: hidden; text-overflow: ellipsis; }
	.dot { width: 8px; height: 8px; flex: none; border-radius: 50%; background: var(--ok); }
	.dot.warn { background: var(--wn); }
	ul { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 2px; }
	li a, li .off { display: flex; align-items: center; gap: 10px; min-height: 40px; padding: 0 10px; border-radius: 8px; color: var(--t2); text-decoration: none; }
	.drawer li a, .drawer li .off { min-height: 44px; font-size: 15px; }
	li a:hover { background: var(--sb); text-decoration: none; }
	li a[aria-current='page'] { background: var(--as); color: var(--at); font-weight: 600; box-shadow: inset 3px 0 0 var(--ac); }
	li .off { color: var(--pa); cursor: default; }
	.foot { margin-top: auto; padding-top: 16px; border-top: 1px solid var(--bd); display: flex; flex-direction: column; gap: 10px; }
	.guide { display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 0 10px; border-radius: 8px; color: var(--t2); text-decoration: none; font-size: 13px; }
	.guide:hover { background: var(--sb); color: var(--tx); }
	.picker { position: relative; }
	.themebtn { width: 100%; display: flex; align-items: center; gap: 10px; min-height: 44px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: transparent; color: var(--t2); font: inherit; cursor: pointer; }
	.themebtn strong { color: var(--tx); font-weight: 600; }
	.tlabel { flex: 1 1 auto; min-width: 0; text-align: left; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
	.sw { width: 16px; height: 16px; flex: none; border-radius: 50%; box-shadow: inset 0 0 0 1px var(--swatch-ring); }
	.list { position: absolute; left: 0; right: 0; bottom: calc(100% + 6px); padding: 6px; border-radius: 12px; background: var(--popover); border: 1px solid var(--bd); box-shadow: var(--popover-shadow); z-index: 20; }
	.list li { display: flex; align-items: center; gap: 10px; min-height: 40px; padding: 0 10px; border-radius: 8px; font-size: 13px; color: var(--t2); cursor: pointer; }
	.list li:hover { background: var(--sb); }
	.list li[aria-selected='true'] { background: var(--as); color: var(--at); font-weight: 600; }
	.who { display: flex; align-items: center; gap: 8px; padding: 4px 4px 4px 8px; }
	.avatar { width: 30px; height: 30px; flex: none; border-radius: 50%; background: var(--as); color: var(--at); display: grid; place-items: center; font-size: 12px; font-weight: 600; }
	.whoinfo { flex: 1 1 auto; display: flex; flex-direction: column; min-width: 0; }
	.whoinfo > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.uname { font-weight: 500; overflow: hidden; text-overflow: ellipsis; }
	.out { margin-left: auto; width: 36px; height: 36px; flex: none; display: inline-flex; align-items: center; justify-content: center; border-radius: 8px; border: 1px solid var(--bd); background: transparent; color: var(--t2); cursor: pointer; }
	.out:hover { border-color: var(--pa); }
	.key + .out { margin-left: 0; }
	.badge { margin-left: auto; min-width: 18px; padding: 1px 6px; box-sizing: border-box; border-radius: 999px; background: var(--as); color: var(--at); font-size: 11px; font-weight: 600; text-align: center; }
</style>
