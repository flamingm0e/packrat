<script>
	// Phone top bar (approved phone design): logo, host status, menu button.
	// The logo and name go back to Overview in one tap (owner, 2026-12-13).
	import Mark from './Mark.svelte';
	let { status = null, alerts = 0, onmenu = () => {} } = $props();
</script>

<header class="bar">
	<a class="home" href="/" aria-label="Packrat: go to Overview">
		<span class="logo"><Mark size={36} /></span>
		<span class="word">Packrat</span>
	</a>
	<span class="host"><span class="dot" class:warn={alerts > 0}></span><span class="mono">{status?.hostname ?? '…'}</span></span>
	<button class="menu" onclick={onmenu} aria-label="Open menu">
		<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M4 7h16M4 12h16M4 17h16" /></svg>
	</button>
</header>

<style>
	.bar { position: sticky; top: 0; z-index: 15; display: flex; align-items: center; gap: 10px; height: 56px; padding: 0 8px 0 14px; background: var(--sf); border-bottom: 1px solid var(--bd); -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); }
	.home { display: inline-flex; align-items: center; gap: 10px; min-height: 44px; border-radius: 10px; color: var(--tx); text-decoration: none; }
	.home:hover { text-decoration: none; }
	.logo { display: inline-flex; color: var(--tx); }
	.word { font-weight: 800; font-size: 17px; letter-spacing: -0.03em; }
	.host { margin-left: auto; display: inline-flex; align-items: center; gap: 6px; max-width: 45%; padding: 5px 10px; border-radius: 999px; background: var(--sb); font-size: 12px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
	.dot { width: 8px; height: 8px; flex: none; border-radius: 50%; background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.menu { width: 44px; height: 44px; flex: none; display: inline-flex; align-items: center; justify-content: center; border: 0; border-radius: 10px; background: transparent; color: var(--tx); cursor: pointer; }
</style>
