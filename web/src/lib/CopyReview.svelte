<script>
	const id = $props.id();
	// The review of a copy between shares, pools and disks (Phase 16, design
	// files-copy/Main.dc.html, step "review"): what goes where, the size, the
	// room and the exact command, before anything is written. When different
	// files have the names, it asks whether to replace them (Q55).
	import { onMount } from 'svelte';
	import { size } from '#lib/format.js';

	let { plan, toName, admin = true, busy = false, error = '', onback, onreplace, onstart } = $props();
	let el = $state();
	onMount(() => el?.scrollIntoView({ block: 'nearest', behavior: 'smooth' }));

	const n = (x) => x.toLocaleString('en-US');
	const files = (x) => `${n(x)} ${x === 1 ? 'file' : 'files'}`;
	const names = $derived(plan.paths.map((p) => p.split('/').pop()).join(', '));
	const going = $derived(plan.paths.length - (plan.stays?.length ?? 0));
	const facts = $derived([
		['From', plan.from ? `${plan.from}: ${names}` : plan.paths.join(', ')],
		['Into', plan.into],
		['Size', `${size(plan.bytes)} in ${files(plan.files)}` + (plan.same ? `; ${files(plan.same)} already there, ${size(plan.new_bytes)} to copy` : '')],
		['Room', `${size(plan.free)} free${plan.new_bytes > plan.free ? ': not enough' : ''}`],
		['Owners', plan.owners],
		...(plan.replaces_count ? [['Replaced', `${files(plan.replaces_count)}, ${size(plan.replaces_bytes)}. The old ones go to the recycle bin of ${plan.bins.join(', ')} for 14 days, and take up room there until then.`]] : []),
		...(plan.origin_bins?.length ? [['Originals', `Then go to the recycle bin of ${plan.origin_bins.join(', ')} for 14 days`]] : []),
		...(plan.stays?.length || plan.differ_count || plan.replaces_count ? [] : [['Name taken', 'None of the files there is in the way.']])
	]);
	// a share user's move never replaces a file
	const asks = $derived((!plan.move || admin) && (plan.can_differ > 0 || !!plan.replace));
	const choices = $derived([
		['', plan.move ? 'Leave the item where it is' : 'Skip it', plan.move ? 'An item moves whole or not at all.' : 'The file there stays as it is.'],
		['newer', 'Replace it if the copy is newer', files(plan.can_newer)],
		['differ', 'Replace it if it differs', `${files(plan.can_differ)}: another size or date, older ones too`]
	]);
	// the choice being reviewed, until its review is here
	let picked = $state(null);
	const choice = $derived(picked ?? plan.replace ?? '');
	async function choose(v) { picked = v; await onreplace(v); picked = null; }
</script>

{#snippet list(title, names, count)}
	{#if count}
		<div class="names">
			<strong>{title} ({n(count)})</strong>
			<ul class="mono">{#each names as f, i (i)}<li>{f}</li>{/each}</ul>
			{#if count > names.length}<span class="cap">… and {n(count - names.length)} more</span>{/if}
		</div>
	{/if}
{/snippet}

<section class="card rv" aria-labelledby="{id}-cprv-h" bind:this={el}>
	<h2 id="{id}-cprv-h">{plan.move ? 'Move' : 'Copy'} {plan.paths.length} {plan.paths.length === 1 ? 'item' : 'items'} to {toName}</h2>
	<dl>{#each facts as [k, v] (k)}<dt>{k}</dt><dd>{v}</dd>{/each}</dl>
	{#if asks}
		<fieldset>
			<legend>If a file is already there</legend>
			{#each choices as [v, name, note] (v)}
				<label><input type="radio" name="{id}-cprv-replace" value={v} checked={choice === v} disabled={busy} onchange={() => choose(v)} /><span>{name}<small>{note}</small></span></label>
			{/each}
			<div class="cap">Files only {toName} has are never deleted, and a file never replaces a folder.</div>
		</fieldset>
	{/if}
	{@render list('Not moved, nor copied', plan.stays ?? [], plan.stays?.length)}
	{@render list('Replaced', plan.replaces, plan.replaces_count)}
	{@render list('Not copied: a different file has the name', plan.differ, plan.differ_count)}
	{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
	{#each plan.notes ?? [] as t, i (i)}<p class="note info">{t}</p>{/each}
	{#if plan.problem}
		<p class="note err" role="alert">{plan.problem}</p>
	{:else}
		<div class="col">
			<div class="cap">What Packrat will run</div>
			<pre class="mono">{plan.command}</pre>
			<div class="mono cap wrap">Same thing from a terminal: {plan.pkr}</div>
		</div>
	{/if}
	{#if error}<p class="note err" role="alert">{error}</p>{/if}
	<div class="btns">
		<button class="btn" disabled={busy} onclick={onback}>Back</button>
		{#if !plan.problem}<button class="primary" disabled={busy} onclick={onstart}>{busy ? (picked === null ? 'Starting…' : 'Looking at the files…') : plan.replaces_count ? `${plan.move ? 'Move' : 'Copy'}, and replace ${files(plan.replaces_count)}` : plan.move ? `Move ${going} ${going === 1 ? 'item' : 'items'}` : 'Copy as a job'}</button>{/if}
	</div>
</section>

<style>
	.rv { padding: 20px; display: flex; flex-direction: column; gap: 14px; }
	h2 { margin: 0; font-size: 17px; font-weight: 600; overflow-wrap: anywhere; }
	dl { margin: 0; display: grid; grid-template-columns: minmax(76px, auto) minmax(0, 1fr); gap: 10px 20px; font-size: 13px; line-height: 1.5; }
	dt { color: var(--mu); }
	dd { margin: 0; overflow-wrap: anywhere; }
	fieldset { margin: 0; padding: 0; border: 0; min-width: 0; display: flex; flex-direction: column; }
	legend { padding: 0 0 4px; font-size: 13px; color: var(--mu); }
	label { display: flex; align-items: center; gap: 10px; min-height: 44px; font-size: 13px; line-height: 1.4; cursor: pointer; }
	input { flex: none; width: 18px; height: 18px; margin: 0; accent-color: var(--ac); }
	small { display: block; font-size: 12px; color: var(--mu); }
	.names { display: flex; flex-direction: column; gap: 6px; font-size: 13px; }
	strong { font-weight: 600; }
	ul { margin: 0; padding-left: 18px; font-size: 12px; line-height: 1.6; max-height: 240px; overflow: auto; overflow-wrap: anywhere; }
	.col { display: flex; flex-direction: column; gap: 8px; }
	.cap { font-size: 12px; line-height: 1.6; color: var(--mu); }
	.wrap { overflow-wrap: anywhere; }
	pre { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--sb); color: var(--tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.btns { display: flex; flex-wrap: wrap; gap: 8px; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; display: inline-flex; align-items: center; justify-content: center; gap: 8px; }
	.primary:disabled, .btn:disabled { opacity: 0.45; cursor: not-allowed; }
	.btns .btn { min-height: 44px; }
</style>
