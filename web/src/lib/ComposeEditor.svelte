<script>
	// Docker › a stack's compose file, and editing it (Phase 10, owner
	// 2026-12-12; design DockerComposeEdit.dc.html). Review checks it with
	// docker compose config and shows the change; a file that changed on
	// disk since it was opened is never saved over.
	import { tick } from 'svelte';
	import { api } from './api.js';

	let { stack, readOnly = false, ago = (t) => t, onsaved = () => {}, onredeploy = () => {} } = $props();
	let editing = $state(false), text = $state(''), base = $state(''), opened = $state(null);
	let plan = $state(null), err = $state(''), busy = $state(false), result = $state(null);

	const name = $derived(stack.files[0]?.split('/').pop());
	const identity = $derived(JSON.stringify([stack.name, stack.files]));
	let deploy = $state(null);
	$effect(() => { identity; editing = false; plan = null; err = ''; result = null; });

	let card = $state();
	function start() {
		text = stack.compose || ''; base = stack.compose_hash || ''; opened = new Date();
		editing = true; plan = null; err = ''; result = null;
		tick().then(() => card?.scrollIntoView({ block: 'start' }));
	}
	const req = (redeploy) => ({ action: 'edit', name: stack.name, compose: text, base, redeploy });
	async function review() {
		busy = true; err = ''; plan = null;
		const current = identity;
		try {
			const [saveOnly, restart] = await Promise.all([api.planStack(req(false)), api.planStack(req(true))]);
			if (current !== identity) return;
			if (JSON.stringify(saveOnly.check) !== JSON.stringify(restart.check) || JSON.stringify(saveOnly.warnings) !== JSON.stringify(restart.warnings)) {
				throw new Error('The configuration changed during review. Review it again.');
			}
			plan = saveOnly; deploy = restart;
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function save(redeploy) {
		busy = true; err = '';
		try {
			const pl = redeploy ? deploy : plan;
			result = await api.applyStack({ ...req(redeploy), revision: pl.revision });
			if (result.ok) { editing = false; plan = null; onsaved(); }
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	// Tab indents two spaces instead of leaving the box
	function key(e) {
		if (e.key !== 'Tab' || e.shiftKey) return;
		e.preventDefault();
		const t = e.currentTarget, s = t.selectionStart;
		text = text.slice(0, s) + '  ' + text.slice(t.selectionEnd);
		requestAnimationFrame(() => { t.selectionStart = t.selectionEnd = s + 2; });
	}
	const lines = $derived(text.split('\n').length);
	let gutter = $state();
	const sync = (e) => { if (gutter) gutter.scrollTop = e.currentTarget.scrollTop; };
	const changed = $derived(text !== (stack.compose || ''));
	const conflict = $derived(err.includes('changed on disk'));
</script>

<section class="card ce" class:editing bind:this={card} aria-labelledby="cf-h">
	<div class="row" style="align-items: center; gap: 8px">
		<h2 id="cf-h" class="mono" style="flex: 1; margin: 0">{name}</h2>
		{#if editing}<span class="small muted">editing</span>
		{:else}
			{#if stack.compose_changed}<span class="small muted">last change {ago(stack.compose_changed)}</span>{/if}
			{#if stack.managed && stack.compose}<button class="btn sm" disabled={readOnly} onclick={start}>Edit</button>{/if}
		{/if}
	</div>
	{#if !editing}
		<pre class="mono code compose">{stack.compose || '(empty)'}</pre>
		{#if result?.ok}
			{#if result.log.some((l) => l.includes('up -d'))}<p class="note ok" role="status">Saved and redeployed.</p>
			{:else if stack.running > 0}
				<div class="note ok saved" role="status"><span>Saved. The containers keep their old settings until you redeploy.</span><button class="btn sm" disabled={readOnly} onclick={() => { result = null; onredeploy(); }}>Redeploy…</button></div>
			{:else}<p class="note ok" role="status">Saved.</p>{/if}
		{/if}
		{#if !stack.managed}<p class="small muted" style="margin: 0">Adopt the stack to edit its compose file here.</p>{/if}
	{:else}
		{#if !plan}
			<div class="ed">
				<pre class="gut mono" bind:this={gutter} aria-hidden="true">{Array.from({ length: lines }, (_, i) => i + 1).join('\n')}</pre>
				<textarea class="mono" disabled={busy} bind:value={text} onkeydown={key} onscroll={sync} spellcheck="false" autocomplete="off" aria-label="The compose file"></textarea>
			</div>
			<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
				<span class="small muted" style="flex: 1">Tab indents two spaces. Nothing changes until you review and save.</span>
				<button class="btn" disabled={busy} onclick={() => { editing = false; err = ''; }}>Cancel</button>
				<button class="primary" disabled={busy || !changed} onclick={review}>{busy ? 'Checking…' : 'Review…'}</button>
			</div>
		{:else}
			<p class="note ok">It checks out (docker compose config, with the stack's .env).</p>
			<strong class="small">What changes</strong>
			<pre class="mono code diff">{#each plan.diff ?? [] as l, i (i)}<span class:add={l.startsWith('+ ')} class:del={l.startsWith('- ')}>{l}</span>{'\n'}{/each}</pre>
			{#if plan.check?.mounts?.length}
				<strong class="small">Storage it uses</strong>
				<div class="mts">
					{#each plan.check.mounts as m, i (i)}<span>{m.service}</span><span class="mono">{m.host} → {m.target}{m.read_only ? ' (read only)' : ''}</span><span class:warnc={m.snapraid}>{m.where || '—'}</span>{/each}
				</div>
			{/if}
			{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
			<p class="small muted">Save and redeploy also runs <code>{deploy.commands.at(-1)}</code>.</p>
			{#each plan.notes ?? [] as n, i (i)}{#if !n.startsWith('Saved only')}<p class="note info">{n}</p>{/if}{/each}
			<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
				<span class="mono small muted" style="flex: 1">{plan.pkr}</span>
				<button class="btn" disabled={busy} onclick={() => (plan = null)}>Back to editing</button>
				<button class="btn" disabled={busy || readOnly} onclick={() => save(false)}>Save</button>
				<button class="primary" disabled={busy || readOnly} onclick={() => save(true)}>{busy ? 'Saving…' : 'Save and redeploy'}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to save.</p>{/if}
		{/if}
		{#if err}
			<p class="note {conflict ? 'warn' : 'err'}" role="alert">{err}</p>
			{#if conflict}<div><button class="btn" onclick={() => { onsaved(); editing = false; err = ''; }}>Open the new version</button></div>{/if}
		{/if}
		{#if result && !result.ok}<p class="note err" role="alert">{result.error}</p>{/if}
	{/if}
</section>

<style>
	.ce { display: flex; flex-direction: column; gap: 10px; min-width: 0; }
	/* the whole row of cards while editing, and most of the window's height */
	.editing { grid-column: 1 / -1; scroll-margin-top: 16px; }
	@media (max-width: 760px) { .editing { scroll-margin-top: 72px; } } /* below the top bar */
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; }
	.compose { max-height: 420px; overflow-y: auto; white-space: pre; }
	.diff { white-space: pre-wrap; max-height: max(320px, calc(100vh - 460px)); overflow-y: auto; }
	.diff .add { color: var(--ok); }
	.diff .del { color: var(--er); }
	.ed { display: grid; grid-template-columns: auto 1fr; border: 1px solid var(--ac); border-radius: 10px; overflow: hidden; background: var(--code); height: max(440px, calc(100vh - 260px)); min-height: 200px; resize: vertical; }
	.gut { margin: 0; padding: 12px 8px; text-align: right; color: var(--mu); font-size: 12px; line-height: 1.7; border-right: 1px solid var(--bd); overflow: hidden; user-select: none; }
	textarea { resize: none; border: 0; outline: none; background: transparent; color: var(--code-tx); padding: 12px 14px; font-size: 12px; line-height: 1.7; white-space: pre; overflow: auto; tab-size: 2; }
	.mts { display: grid; grid-template-columns: auto 1fr auto; gap: 6px 12px; font-size: 12px; }
	.warnc { color: var(--wn); }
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
