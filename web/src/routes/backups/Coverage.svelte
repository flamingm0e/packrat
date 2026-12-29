<script>
	// The 3-2-1 check (Phase 18 part 4; design canvas/nas-recovery/Coverage):
	// each share and stack, and the datasets in neither, with their copies,
	// and which destinations are away from here.
	import { api } from '#lib/api.js';
	import { size } from '#lib/format.js';
	import { keepSizes, kindOf, SHOW } from '#lib/coverage.js';

	let { view = $bindable(), readOnly, when, onbackup } = $props();
	let show = $state('all'), open = $state(''), busy = $state(''), error = $state('');

	// measured once the list is there: it can take a few seconds
	$effect(() => {
		let on = true;
		api.coverage(true).then((v) => { if (on) view = v; }).catch((e) => { if (on) error = e.message; });
		return () => (on = false);
	});
	const rows = $derived(view.items.filter(SHOW.find((x) => x[0] === show)[2]));
	const PILL = { bad: 'err', late: 'warn', skip: 'idle', unknown: 'idle' };
	const pill = (i) => PILL[i.state] ?? (i.offsite ? 'ok' : 'idle');

	async function mark(id, q) {
		busy = id; error = '';
		try {
			view = keepSizes(await api.markCoverage(q), view);
		} catch (e) { error = e.message; }
		busy = '';
	}
</script>

<section class="card stack" aria-labelledby="cov-h">
	<h2 id="cov-h">What’s covered</h2>
	<p class="t2">Each share and stack, and the datasets in neither, with the copies Packrat’s own plans and jobs make. Backups made by other programs aren’t known here.</p>
	{#each view.problems as p (p)}<p class="note warn">{p}</p>{/each}
	{#if error}<p class="note err" role="alert">{error}</p>{/if}
	<div class="chips" role="group" aria-label="Show">
		{#each SHOW as [k, l, f] (k)}<button aria-pressed={show === k} onclick={() => (show = k)}>{l} <span class="cnt">{view.items.filter(f).length}</span></button>{/each}
	</div>
	<div>
		{#each rows as i (i.id)}
			<div class="row1">
				<button class="head" aria-expanded={open === i.id} onclick={() => (open = open === i.id ? '' : i.id)}>
					<span class="name"><span class="mono">{i.name}</span><span class="small muted">{kindOf(i)}{i.bytes == null ? '' : ` · ${i.partial ? 'over ' : ''}${size(i.bytes)}`}</span></span>
					<span class="sum">{i.summary}</span>
					<span class="verdict"><span class="pill {pill(i)}">{i.verdict}</span></span>
				</button>
				{#if open === i.id}
					<div class="more">
						{#each i.copies as c, n (n)}
							<div class="copy"><span class="muted lab">{c.label}</span><span class="txt">{#if c.link}<a href={c.link}>{c.text}</a>{:else}{c.text}{/if}</span><span class:warnt={c.late} class="muted">{[c.last ? when(c.last) : '', c.tested ? 'restores tested ' + when(c.tested) : '', c.note].filter(Boolean).join('; ')}</span></div>
						{/each}
						{#each i.notes as t (t)}<p class="t2 mut">{t}</p>{/each}
						{#if i.state === 'bad'}
							<div class="acts">
								<button class="primary" disabled={readOnly} onclick={() => onbackup(i)}>Back it up…</button>
								<button class="btn" disabled={readOnly || !!busy} onclick={() => mark(i.id, { item: i.id, needed: false })}>Not needed</button>
							</div>
						{:else if i.state === 'skip'}
							<div class="acts"><button class="btn" disabled={readOnly || !!busy} onclick={() => mark(i.id, { item: i.id, needed: true })}>Count it again</button></div>
						{/if}
					</div>
				{/if}
			</div>
		{:else}
			<p class="small muted" style="margin: 0">{view.items.length ? 'Nothing here.' : 'There are no shares, stacks or datasets yet.'}</p>
		{/each}
	</div>
	<p class="t2 mut">Snapshots and a pool’s redundancy aren’t counted: they are on the same disks. Packrat sees that a copy was made; only a restore shows that it can be read. A restic plan can test one every month; for the rest, open a file from it now and then.</p>
</section>

{#if view.destinations.length}
	<section class="card stack" aria-labelledby="dest-h">
		<h2 id="dest-h">Where the copies are</h2>
		<p class="t2">Packrat can’t know where a server or a disk stands. Say which are away from this NAS’s building.</p>
		<div>
			{#each view.destinations as d (d.id)}
				<div class="dest">
					<span class="name"><span class="mono">{d.name}</span><span class="small muted">{d.what}{d.check ? ` · last check ${when(d.check.at)}${d.check.state === 'failed' ? ', failed' : d.check.state === 'canceled' ? ', canceled' : ''}` : ''}</span></span>
					{#if d.here}<span class="here muted">On this NAS</span>
					{:else}<button type="button" class="switch" role="switch" aria-checked={d.offsite} aria-label="{d.name} is offsite" disabled={readOnly || !!busy} onclick={() => mark(d.id, { destination: d.id, offsite: !d.offsite })}><span class="track" aria-hidden="true"><span></span></span>Offsite</button>{/if}
				</div>
			{/each}
		</div>
		<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">pkr backup coverage</span></div>
	</section>
{/if}

<style>
	.stack { display: flex; flex-direction: column; gap: 14px; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.t2 { margin: 0; font-size: 13px; line-height: 1.5; color: var(--t2); }
	.cnt { opacity: 0.75; }
	.chips button { min-height: 44px; padding: 0 14px; font-size: 13px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.primary { padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.mut { color: var(--mu); }
	.row1 { border-top: 1px solid var(--bd); }
	.head { width: 100%; display: flex; flex-wrap: wrap; align-items: center; gap: 4px 12px; min-height: 56px; padding: 10px 4px; border: 0; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.name { flex: 1 1 170px; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
	.name .mono { font-size: 14px; font-weight: 500; overflow-wrap: anywhere; }
	.name .small { overflow-wrap: anywhere; }
	.sum { flex: 2 1 220px; min-width: 0; font-size: 13px; color: var(--t2); overflow-wrap: anywhere; }
	.verdict { flex: 0 1 220px; display: flex; }
	.more { padding: 4px 4px 16px; display: flex; flex-direction: column; gap: 10px; }
	.copy { display: flex; flex-wrap: wrap; gap: 2px 14px; font-size: 13px; }
	.copy .lab { flex: 0 0 110px; }
	.copy .txt { flex: 1 1 200px; min-width: 0; overflow-wrap: anywhere; }
	.copy .warnt { color: var(--wn); }
	.acts { display: flex; flex-wrap: wrap; gap: 8px; }
	.acts button { min-height: 44px; }
	.dest { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 16px; padding: 6px 0; border-top: 1px solid var(--bd); }
	.here { font-size: 13px; min-height: 44px; display: inline-flex; align-items: center; }
	.switch { display: inline-flex; align-items: center; gap: 10px; min-height: 44px; padding: 0; border: 0; background: transparent; color: var(--tx); font: inherit; font-size: 13px; font-weight: 500; cursor: pointer; }
	.switch:disabled { opacity: 0.6; cursor: default; }
	.track { width: 44px; height: 26px; flex: none; box-sizing: border-box; border-radius: 13px; padding: 3px; display: flex; background: var(--pa); }
	.track span { width: 20px; height: 20px; border-radius: 50%; background: var(--code-tx); box-shadow: var(--knob-shadow); }
	.switch[aria-checked='true'] .track { justify-content: flex-end; background: var(--ac); }
</style>
