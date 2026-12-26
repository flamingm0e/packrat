<script>
	import '../app.css';
	import '@fontsource/inter/400.css';
	import '@fontsource/inter/500.css';
	import '@fontsource/inter/600.css';
	import '@fontsource/inter/700.css';
	import '@fontsource/jetbrains-mono/400.css';
	import Mark from '../../../web/src/lib/Mark.svelte';
	import Search from '#lib/Search.svelte';
	import { page } from '$app/state';

	let { data, children } = $props();
	const guide = $derived(`/docs/${data.release.minor}/`);
	const here = $derived(page.url.pathname);
	let menu = $state(false);
	let searching = $state(false);
	let theme = $state('dark');

	$effect(() => {
		theme = document.documentElement.dataset.theme || 'dark';
		const key = (e) => {
			const t = e.target;
			if (e.key === '/' && !searching && !(t instanceof HTMLInputElement || t instanceof HTMLTextAreaElement || t instanceof HTMLSelectElement)) {
				e.preventDefault();
				searching = true;
			}
		};
		window.addEventListener('keydown', key);
		return () => window.removeEventListener('keydown', key);
	});
	$effect(() => {
		here;
		menu = false;
	});

	function flip() {
		theme = theme === 'dark' ? 'light' : 'dark';
		document.documentElement.dataset.theme = theme;
		localStorage.setItem('packrat-docs-theme', theme);
	}
	const links = $derived([
		{ href: guide, label: 'Guide', on: here.startsWith('/docs/') && !here.endsWith('/cli/') },
		{ href: guide + 'cli/', label: 'pkr reference', on: here.endsWith('/cli/') },
		{ href: '/releases/', label: 'Releases', on: here.startsWith('/releases/') },
		{ href: '/download/', label: 'Download', on: here.startsWith('/download/') }
	]);
	// The version of the guide a docs page shows, for the search.
	const ver = $derived(here.match(/^\/docs\/([^/]+)\//)?.[1] ?? data.release.minor);
</script>


<a class="skip" href="#main">Skip to the content</a>
<header>
	<div class="wrap bar">
		<a class="brand" href="/"><Mark size={30} /> Packrat <span>docs</span></a>
		<nav aria-label="Site" class="links">
			{#each links as l (l.href)}<a href={l.href} aria-current={l.on ? 'page' : undefined}>{l.label}</a>{/each}
		</nav>
		<span class="grow"></span>
		<button class="search" onclick={() => (searching = true)} aria-label="Search the guide" aria-keyshortcuts="/">
			<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" /></svg>
			<span class="search-label">Search the guide</span><kbd>/</kbd>
		</button>
		<button class="icon" onclick={flip} aria-label={theme === 'dark' ? 'Switch to light mode' : 'Switch to dark mode'}>
			{#if theme === 'dark'}
				<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="12" cy="12" r="4" /><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" /></svg>
			{:else}
				<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" /></svg>
			{/if}
		</button>
		<button class="icon menu-btn" onclick={() => (menu = !menu)} aria-expanded={menu} aria-controls="site-menu" aria-label="Menu">
			<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M4 6h16M4 12h16M4 18h16" /></svg>
		</button>
	</div>
	{#if menu}
		<nav id="site-menu" aria-label="Site" class="phone-links">
			{#each links as l (l.href)}<a href={l.href} aria-current={l.on ? 'page' : undefined}>{l.label}</a>{/each}
		</nav>
	{/if}
</header>

<div id="main">{@render children()}</div>

<footer>
	<div class="wrap foot">
		<span>Packrat {data.release.version} is free software under the GNU GPL, version 3 or later.</span>
		<span class="grow"></span>
		<a href="/releases/">Release notes</a>
		<a href="/third-party-notices.txt" data-sveltekit-reload>Third-party notices</a>
		<a href="/download/#checking-a-download">Release signing key</a>
	</div>
</footer>

{#if searching}<Search {ver} onclose={() => (searching = false)} />{/if}

<style>
	.skip { position: absolute; left: -999px; top: 8px; z-index: 30; padding: 8px 12px; border-radius: 8px; background: var(--pop); color: var(--tx); }
	.skip:focus { left: 8px; }
	header { position: sticky; top: 0; z-index: 10; border-bottom: 1px solid var(--bd); background: var(--bar); backdrop-filter: blur(14px); -webkit-backdrop-filter: blur(14px); }
	.bar { display: flex; align-items: center; gap: 20px; min-height: 68px; max-width: 1360px; }
	.brand { display: flex; align-items: center; gap: 10px; color: var(--tx); font-weight: 700; font-size: 17px; }
	.brand:hover { text-decoration: none; color: var(--tx); }
	.brand span { font-weight: 500; color: var(--mu); }
	.links { display: flex; gap: 22px; font-size: 14px; font-weight: 500; }
	.links a, .phone-links a { color: var(--t2); }
	.links a[aria-current='page'] { color: var(--tx); box-shadow: inset 0 -2px 0 var(--ac); padding-bottom: 4px; }
	.links a:hover { color: var(--tx); text-decoration: none; }
	.grow { flex: 1; }
	.search { display: flex; align-items: center; gap: 10px; width: 280px; height: 40px; padding: 0 12px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--mu); font-size: 14px; }
	.search kbd { margin-left: auto; font-size: 12px; padding: 1px 6px; border-radius: 5px; border: 1px solid var(--bd2); }
	.icon { width: 44px; height: 44px; border-radius: 10px; border: 1px solid var(--bd); background: transparent; color: var(--t2); display: grid; place-items: center; }
	.menu-btn { display: none; }
	.phone-links { display: flex; flex-direction: column; padding: 4px 16px 12px; border-top: 1px solid var(--bd); }
	.phone-links a { padding: 10px 0; font-weight: 500; }
	.phone-links a[aria-current='page'] { color: var(--at); }
	footer { border-top: 1px solid var(--bd); margin-top: 40px; }
	.foot { display: flex; flex-wrap: wrap; gap: 12px 28px; padding-top: 26px; padding-bottom: 26px; font-size: 13px; color: var(--mu); max-width: 1360px; }
	.foot a { color: var(--t2); }
	@media (max-width: 960px) {
		.links { display: none; }
		.menu-btn { display: grid; }
		.search { width: 44px; height: 44px; padding: 0; justify-content: center; }
		.search-label, .search kbd { display: none; }
		.bar { gap: 8px; }
		.icon { border: none; }
		.search { border: none; background: transparent; color: var(--t2); }
	}
</style>
