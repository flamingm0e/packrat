<script>
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	import { applyDefault, applyFonts } from '#lib/theme.js';
	import { tabTitle } from '#lib/title.js';
	import { afterSignIn } from '#lib/signin.js';
	import Mark from '#lib/Mark.svelte';

	let state = $state(null);       // GET /api/v1/auth/state
	let step = $state('password');  // password | totp
	let username = $state('admin'), password = $state(''), code = $state('');
	let error = $state(''), busy = $state(false);

	const fp = $derived(state?.tls_fingerprint ? `${state.tls_fingerprint.slice(0, 23)} … ${state.tls_fingerprint.slice(-8)}` : '');

	async function loadState() {
		try {
			state = await api.authState();
			applyDefault(state.theme); applyFonts(state.fonts);
			if (state.setup === 'code') return goto('/setup');
			if (state.user) location.href = afterSignIn(state);
		} catch (e) {
			error = e.message;
		}
	}
	// While there is no admin yet, check every few seconds so the page
	// moves on by itself after `pkr admin init`.
	$effect(() => {
		loadState();
		const t = setInterval(() => { if (state && !state.admin_exists) loadState(); }, 4000);
		return () => clearInterval(t);
	});

	async function submit(e) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			const res = await api.login(username, password, step === 'totp' ? code.replace(/\s/g, '') : undefined);
			// A full page load, not goto: after an upgrade (which logs everyone
			// out) the pages already loaded in this tab are the old version's.
			// A share user (role "user") goes to Files or their desktop; anyone
			// goes to the page they opened, else where their desktop says.
			location.href = afterSignIn({ role: res?.role, start: res?.start, setup: state?.setup });
			return;
		} catch (err) {
			if (err.code === 'totp_required') {
				step = 'totp';
			} else {
				error = err.message;
				if (err.code === 'bad_totp') code = '';
			}
		} finally {
			busy = false;
		}
	}
</script>

<svelte:head><title>{tabTitle(state?.hostname, 'Log in')}</title></svelte:head>

<div class="screen">
	<div class="lglows" aria-hidden="true"><i></i><i></i><i></i></div>

	<main class="card">
		<div class="brand">
			<Mark size={84} />
			<div class="word">Packrat</div>
			{#if state}<div class="host mono">{state.hostname}</div>{/if}
		</div>

		{#if state && !state.admin_exists}
			<div class="center stack">
				<h1>No admin account yet</h1>
				<p class="sub">For safety, the first account is created on the NAS itself, so nobody else on your network can claim it. On the NAS, run:</p>
				<div class="cmd mono">sudo pkr admin init</div>
				<p class="sub small">This page moves on by itself once the account exists.</p>
			</div>
		{:else if state}
			<form class="stack" onsubmit={submit}>
				<div class="center">
					<h1>{step === 'totp' ? 'Two-factor code' : 'Welcome back'}</h1>
					<p class="sub">{step === 'totp' ? 'Enter the code from your authenticator app.' : `Log in to manage ${state.hostname}.`}</p>
				</div>
				{#if error}<div class="err" role="alert">{error}</div>{/if}
				{#if step === 'password'}
					<label>Username
						<span class="field">
							<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 21v-1a5 5 0 0 0-5-5H9a5 5 0 0 0-5 5v1" /><circle cx="12" cy="8" r="4" /></svg>
							<input bind:value={username} autocomplete="username" required />
						</span>
					</label>
					<label>Password
						<span class="field">
							<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="11" width="16" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" /></svg>
							<!-- svelte-ignore a11y_autofocus -->
							<input type="password" bind:value={password} autocomplete="current-password" required autofocus class:bad={!!error} />
						</span>
					</label>
				{:else}
					<label>6-digit code
						<!-- svelte-ignore a11y_autofocus -->
						<input class="code mono" bind:value={code} inputmode="numeric" autocomplete="one-time-code" required autofocus />
					</label>
				{/if}
				<button type="submit" disabled={busy} >{busy ? '…' : step === 'totp' ? 'Verify' : 'Log in'}</button>
				{#if step === 'totp'}
					<p class="sub small center">Lost your phone? Run <span class="mono">sudo pkr admin totp disable</span> on the NAS.</p>
				{/if}
			</form>
		{/if}
	</main>

	{#if fp}
		<div class="note">
			<div class="row" style="gap: 6px; font-weight: 600">
				<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="11" width="16" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" /></svg>
				<span>HTTPS with a self-signed certificate</span>
			</div>
			<span>Your browser warns about it once. Check the fingerprint matches <span class="mono">pkr status</span> on the NAS:</span>
			<span class="mono" style="overflow-wrap: anywhere" title={state.tls_fingerprint}>SHA-256 {fp}</span>
		</div>
	{/if}
</div>

<style>
	.screen { position: relative; z-index: 2; overflow: hidden; min-height: 100vh; padding: 48px 20px; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 22px; background: var(--login-base); color: var(--login-text); }
	.lglows { position: absolute; inset: 0; pointer-events: none; opacity: var(--login-glow-o); }
	.lglows i { position: absolute; border-radius: 50%; filter: blur(110px); }
	.lglows i:nth-child(1) { width: 560px; height: 560px; left: -140px; top: -120px; background: var(--glow-1); opacity: .9; }
	.lglows i:nth-child(2) { width: 520px; height: 520px; right: -140px; top: 18%; background: var(--glow-2); opacity: .8; }
	.lglows i:nth-child(3) { width: 600px; height: 600px; left: 30%; bottom: -320px; background: var(--glow-3); opacity: .7; }
	.card { position: relative; width: 100%; max-width: 400px; padding: 34px 32px; border-radius: 24px; background: var(--login-card); border: 1px solid var(--login-border); box-shadow: var(--login-shadow); -webkit-backdrop-filter: blur(24px) saturate(150%); backdrop-filter: blur(24px) saturate(150%); display: flex; flex-direction: column; gap: 22px; }
	@media (max-width: 420px) { .card { padding: 28px 22px; } }
	.brand { display: flex; flex-direction: column; align-items: center; gap: 10px; }
	.word { font-weight: 800; font-size: 26px; letter-spacing: -0.03em; color: var(--login-word); }
	.host { font-size: 12px; padding: 4px 10px; border-radius: 999px; background: var(--login-field); border: 1px solid var(--login-field-b); color: var(--login-text-2); }
	.stack { display: flex; flex-direction: column; gap: 16px; }
	.center { text-align: center; }
	h1 { font-size: 21px; color: var(--login-text); }
	.sub { margin: 6px 0 0; color: var(--login-text-2); font-size: 13px; line-height: 1.5; }
	.cmd { padding: 12px 14px; border-radius: 12px; background: var(--login-code); color: var(--login-code-text); border: 1px solid var(--login-field-b); font-size: 14px; }
	label { display: flex; flex-direction: column; gap: 6px; font-weight: 500; font-size: 13px; color: var(--login-text-2); }
	.field { position: relative; display: block; color: var(--login-text-2); }
	.field svg { position: absolute; left: 14px; top: 50%; transform: translateY(-50%); }
	input { outline-color: var(--login-word); width: 100%; min-height: 48px; padding: 0 14px; border-radius: 12px; border: 1px solid var(--login-field-b); background: var(--login-field); color: var(--login-text); font: inherit; font-weight: 400; }
	.field input { padding-left: 42px; }
	input.bad { border: 2px solid var(--login-bad); }
	input.code { min-height: 58px; font-size: 24px; letter-spacing: 0.25em; text-align: center; }
	button { min-height: 50px; border-radius: 999px; border: 0; font: inherit; font-weight: 700; font-size: 15px; cursor: pointer; background: var(--login-btn); color: var(--login-btn-text); box-shadow: var(--login-btn-shadow); }
	button:disabled { opacity: 0.7; cursor: wait; }
	.err { padding: 10px 12px; border-radius: 10px; background: var(--login-err-bg); color: var(--login-err-text); font-size: 13px; font-weight: 500; }
	.note { position: relative; max-width: 400px; width: 100%; padding: 12px 16px; border-radius: 14px; background: var(--login-note); border: 1px solid var(--login-field-b); -webkit-backdrop-filter: blur(12px); backdrop-filter: blur(12px); display: flex; flex-direction: column; gap: 4px; color: var(--login-text-2); font-size: 12px; line-height: 1.5; }
</style>
