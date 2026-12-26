<script>
	// Keep a network change from the NAS's new address. Reaching this page
	// is the proof the NAS answers here; the token in the link (after #, so
	// it's never sent in a request line or logged) says which change. No
	// login: this browser has no session at the new address yet.
	import { onMount } from 'svelte';
	import { api } from '#lib/api.js';
	import { applyDefault, applyFonts } from '#lib/theme.js';
	import { tabTitle } from '#lib/title.js';

	let token = $state(''), state = $state('ask'), error = $state(''), busy = $state(false), host = $state('');
	onMount(async () => {
		token = location.hash.slice(1);
		history.replaceState(null, '', location.pathname); // keep the token out of the history
		try { const s = await api.authState(); applyDefault(s.theme); applyFonts(s.fonts); host = s.hostname; } catch { /* the page works without it */ }
	});
	async function keep() {
		busy = true; error = '';
		try { await api.confirmNetwork(token); state = 'kept'; } catch (e) { error = e.message; }
		busy = false;
	}
</script>

<svelte:head><title>{tabTitle(host, 'Keep the network change')}</title></svelte:head>

<div class="screen">
	<main class="card">
		<div class="center">
			<div class="word">Packrat</div>
			{#if host}<div class="host mono">{host} · {location.host}</div>{/if}
		</div>
		{#if state === 'kept'}
			<div class="center stack">
				<h1>The new settings stay</h1>
				<p class="sub">The NAS answers at this address, and the change is kept.</p>
				<a class="btn" href="/login">Log in here</a>
			</div>
		{:else if !token}
			<div class="center stack">
				<h1>No change to confirm</h1>
				<p class="sub">Open the link the Network page (or pkr) showed when the change was applied.</p>
			</div>
		{:else}
			<div class="center stack">
				<h1>Keep the new network settings?</h1>
				<p class="sub">You reached the NAS at its new address, so the change works. Keep it, or the old settings come back by themselves when the time is up.</p>
				{#if error}<div class="err" role="alert">{error}</div>{/if}
				<button onclick={keep} disabled={busy}>{busy ? 'Keeping…' : 'Keep these settings'}</button>
			</div>
		{/if}
	</main>
</div>

<style>
	.screen { min-height: 100vh; padding: 48px 20px; display: flex; align-items: center; justify-content: center; background: var(--login-base); color: var(--login-text); }
	.card { width: 100%; max-width: 420px; padding: 34px 32px; border-radius: 24px; background: var(--login-card); border: 1px solid var(--login-border); box-shadow: var(--login-shadow); display: flex; flex-direction: column; gap: 22px; }
	.center { text-align: center; display: flex; flex-direction: column; align-items: center; gap: 10px; }
	.stack { gap: 16px; }
	.word { font-weight: 800; font-size: 26px; letter-spacing: -0.03em; color: var(--login-word); }
	.host { font-size: 12px; padding: 4px 10px; border-radius: 999px; background: var(--login-field); border: 1px solid var(--login-field-b); color: var(--login-text-2); }
	h1 { margin: 0; font-size: 21px; }
	.sub { margin: 0; color: var(--login-text-2); font-size: 13px; line-height: 1.5; }
	button, .btn { min-height: 50px; width: 100%; display: inline-flex; align-items: center; justify-content: center; border-radius: 999px; border: 0; font: inherit; font-weight: 700; font-size: 15px; cursor: pointer; background: var(--login-btn); color: var(--login-btn-text); text-decoration: none; }
	button:disabled { opacity: 0.7; cursor: wait; }
	.err { padding: 10px 12px; border-radius: 10px; background: var(--es); color: var(--er); font-size: 13px; font-weight: 500; }
</style>
