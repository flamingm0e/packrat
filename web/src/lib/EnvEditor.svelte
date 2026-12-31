<script>
	// Docker › a managed stack's .env (owner, 2026-12-29), in the manner of
	// ComposeEditor. It holds passwords: the card names the variables, the
	// values come only when asked for, and the review never shows them.
	import { tick, untrack } from 'svelte';
	import { api } from './api.js';

	let { stack, readOnly = false, onsaved = () => {}, onredeploy = () => {} } = $props();
	let env = $state(null), shown = $state(null), loadErr = $state('');
	let editing = $state(false), text = $state(''), was = $state(''), base = $state('');
	let plan = $state(null), deploy = $state(null), err = $state(''), busy = $state(false), result = $state(null);

	const identity = $derived(JSON.stringify([stack.name, stack.files]));
	// only another stack starts over: the page's refreshes hand over a new
	// stack object every few seconds, and a draft stays open through them
	$effect(() => { identity; untrack(() => { env = null; shown = null; stop(); result = null; load(); }); });

	async function load() {
		const current = identity;
		loadErr = '';
		try {
			const e = await api.stackEnv(stack.name);
			if (current === identity) env = e;
		} catch (e) { if (current === identity) loadErr = e.message; }
	}
	async function values(then) {
		const current = identity;
		busy = true; loadErr = '';
		try {
			const e = await api.stackEnv(stack.name, true);
			if (current === identity) then(e);
		} catch (e) { if (current === identity) loadErr = e.message; } finally { busy = false; }
	}
	const show = () => values((e) => { env = { ...e, text: undefined }; shown = e.text; });
	let card = $state();
	const start = () => values((e) => {
		text = was = e.text; base = e.hash;
		editing = true; shown = null; plan = null; err = ''; result = null;
		tick().then(() => card?.scrollIntoView({ block: 'start' }));
	});
	function stop() { editing = false; plan = null; err = ''; text = was = ''; }

	const req = (redeploy) => ({ action: 'env', name: stack.name, env: text, base, redeploy });
	async function review() {
		busy = true; err = ''; plan = null;
		const current = identity;
		try {
			const saveOnly = await api.planStack(req(false)), restart = await api.planStack(req(true));
			if (current !== identity) return;
			plan = saveOnly; deploy = restart;
		} catch (e) { if (current === identity) err = e.message; } finally { busy = false; }
	}
	async function save(redeploy) {
		busy = true; err = '';
		const current = identity;
		try {
			const r = await api.applyStack({ ...req(redeploy), revision: (redeploy ? deploy : plan).revision });
			if (current !== identity) return;
			result = r;
			if (r.ok) stop();
			load(); onsaved();
		} catch (e) { if (current === identity) err = e.message; } finally { busy = false; }
	}
	const conflict = $derived(err.includes('changed on disk'));
</script>

<section class="card ee" class:editing bind:this={card} aria-labelledby="env-h">
	<div class="row" style="align-items: center; gap: 8px">
		<h2 id="env-h" class="mono" style="flex: 1; margin: 0">.env</h2>
		{#if editing}<span class="small muted">editing</span>
		{:else if env}
			{#if env.exists && env.names.length}<button class="btn sm" disabled={busy} onclick={shown === null ? show : () => (shown = null)}>{shown === null ? 'Show values' : 'Hide values'}</button>{/if}
			<button class="btn sm" disabled={readOnly || busy} onclick={start}>{env.exists ? 'Edit' : 'Add'}</button>
		{/if}
	</div>
	{#if !editing}
		{#if shown !== null}<pre class="mono code">{shown}</pre>
		{:else if env?.names.length}<pre class="mono code">{#each env.names as n (n)}{n}=<span class="dots" aria-label="hidden">••••••</span>{'\n'}{/each}</pre>
		{:else if env}<p class="small muted" style="margin: 0">{env.exists ? 'No variables in it.' : 'None. It holds values the compose file reads, such as passwords, beside it and readable by root only.'}</p>{/if}
		{#if loadErr}<p class="note err" role="alert">{loadErr}</p>{/if}
		{#if result?.ok}
			{#if result.log.some((l) => l.includes('up -d'))}<p class="note ok" role="status">Saved and redeployed.</p>
			{:else if stack.running > 0}
				<div class="note ok saved" role="status"><span>Saved. The containers keep their old settings until you redeploy.</span><button class="btn sm" disabled={readOnly} onclick={() => { result = null; onredeploy(); }}>Redeploy…</button></div>
			{:else}<p class="note ok" role="status">Saved.</p>{/if}
		{/if}
	{:else}
		{#if !plan}
			<textarea class="mono" disabled={busy} bind:value={text} spellcheck="false" autocomplete="off" aria-label="The .env file" placeholder="TZ=America/Chicago"></textarea>
			<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
				<span class="small muted" style="flex: 1">One NAME=value a line. Nothing changes until you review and save.</span>
				<button class="btn" disabled={busy} onclick={stop}>Cancel</button>
				<button class="primary" disabled={busy || text === was} onclick={review}>{busy ? 'Checking…' : 'Review…'}</button>
			</div>
		{:else}
			{#if plan.check}<p class="note ok">It checks out (docker compose config).</p>{/if}
			<strong class="small">What changes (names only)</strong>
			<pre class="mono code">{#each plan.diff ?? [] as l, i (i)}<span class:add={l.startsWith('+ ')} class:del={l.startsWith('- ')}>{l}</span>{'\n'}{/each}</pre>
			{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			<p class="small muted">After Save, the containers keep their old values, also through a restart. Save and redeploy also runs <code>{deploy.commands.at(-1)}</code>.</p>
			{#each plan.notes ?? [] as n, i (i)}{#if !n.startsWith('Saved only')}<p class="note info">{n}</p>{/if}{/each}
			<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
				<span class="mono small muted" style="flex: 1">{plan.pkr}</span>
				<button class="btn" disabled={busy} onclick={() => { plan = null; err = ''; }}>Back to editing</button>
				<button class="btn" disabled={busy || readOnly} onclick={() => save(false)}>Save</button>
				<button class="primary" disabled={busy || readOnly} onclick={() => save(true)}>{busy ? 'Saving…' : 'Save and redeploy'}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to save.</p>{/if}
		{/if}
		{#if err}
			<p class="note {conflict ? 'warn' : 'err'}" role="alert">{err}</p>
			{#if conflict}<div><button class="btn" onclick={start}>Open the new version</button></div>{/if}
		{/if}
		{#if result && !result.ok}<p class="note err" role="alert">{result.error}</p>{/if}
	{/if}
</section>

<style>
	.ee { display: flex; flex-direction: column; gap: 10px; min-width: 0; }
	/* the whole row while editing; first, so no gap is left beside compose.yaml */
	.editing { grid-column: 1 / -1; order: -1; scroll-margin-top: 16px; }
	@media (max-width: 760px) { .editing { scroll-margin-top: 72px; } } /* below the top bar */
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow: auto; max-height: 320px; white-space: pre; }
	.dots { color: var(--mu); }
	.add { color: var(--ok); }
	.del { color: var(--er); }
	textarea { resize: vertical; height: max(220px, calc(100vh - 460px)); min-height: 120px; border: 1px solid var(--ac); border-radius: 10px; background: var(--code); color: var(--code-tx); padding: 12px 14px; font-size: 12px; line-height: 1.7; white-space: pre; overflow: auto; }
	.sm { min-height: 36px; font-size: 13px; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.saved { display: flex; flex-wrap: wrap; gap: 8px 12px; align-items: center; justify-content: space-between; }
	.note.ok { background: var(--os); color: var(--ok); }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
</style>
