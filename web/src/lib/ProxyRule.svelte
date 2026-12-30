<script>
	// A reverse proxy name's sign-in (Phase 25; design canvas/proxy-signin,
	// Edit): who may open it, what the app is told, and what skips it.
	import { api } from './api.js';
	import { provider, unverified, verifyHow } from './proxysignin.js';

	let { rule = $bindable(), px, self = false, openPort = null } = $props();
	const id = $props.id();
	let dir = $state(null), dirErr = $state(''), pick = $state(''), typed = $state('');
	const s = $derived(px.signin);
	const who = $derived(provider(s));

	let asked = false;
	$effect(() => {
		if (!rule.require || !s?.key || asked) return;
		asked = true;
		api.proxyPeople().then((d) => (dir = d), (e) => (dirErr = e.message));
	});
	const groups = $derived((dir?.groups ?? []).filter((g) => !rule.groups.includes(g.name)));
	const people = $derived((dir?.people ?? []).filter((p) => !rule.people.includes(p.email)));
	const refused = $derived(unverified(dir?.people ?? [], rule));
	const count = (n) => `${n} ${n === 1 ? 'person' : 'people'}`;
	const group = (n) => dir?.groups.find((g) => g.name === n);
	const person = (e) => dir?.people.find((p) => p.email === e);

	function add(v) {
		const kind = v.slice(0, 2), name = v.slice(2);
		if (kind === 'g:' && !rule.groups.includes(name)) rule.groups.push(name);
		if (kind === 'p:' && !rule.people.includes(name)) rule.people.push(name);
		pick = '';
	}
	function addTyped() {
		const v = typed.trim();
		if (v) add(v.includes('@') ? `p:${v.toLowerCase()}` : `g:${v}`);
		typed = '';
	}
</script>

<div class="rule">
	{#if self}
		<p class="hint">This name goes to Packrat, which has a login of its own. That one stays, so a problem with {who} can’t lock you out of the NAS.</p>
	{:else if !s}
		<p class="hint">To ask for a sign-in before this app opens, set up <strong>Sign-in in front of apps</strong> below first.</p>
	{:else}
		<label class="check strong"><input type="checkbox" bind:checked={rule.require} /> Require sign-in with {who}</label>
		{#if rule.require}
			<fieldset>
				<legend>Who may open it</legend>
				<label class="check"><input type="radio" name="{id}-who" checked={!rule.anyone} onchange={() => (rule.anyone = false)} /> These groups and people</label>
				{#if !rule.anyone}
					<div class="in">
						{#if rule.groups.length + rule.people.length}
							<div class="chips">
								{#each rule.groups as g, i (g)}<span class="chip">{group(g)?.label ?? g} · {group(g) ? count(group(g).people) : 'group'}<button type="button" aria-label="Remove {g}" onclick={() => rule.groups.splice(i, 1)}>×</button></span>{/each}
								{#each rule.people as p, i (p)}<span class="chip">{person(p)?.name ?? p} · person<button type="button" aria-label="Remove {p}" onclick={() => rule.people.splice(i, 1)}>×</button></span>{/each}
							</div>
						{/if}
						{#if s.key && !dirErr}
							<label>Add a group or person
								<select bind:value={pick} disabled={!dir} onchange={() => add(pick)}>
									<option value="">{dir ? 'Choose from Pocket ID…' : 'Asking Pocket ID…'}</option>
									{#if groups.length}<optgroup label="Groups">{#each groups as g (g.name)}<option value="g:{g.name}">{g.label} · {count(g.people)}</option>{/each}</optgroup>{/if}
									{#if people.length}<optgroup label="People">{#each people as p (p.email)}<option value="p:{p.email}" disabled={!p.verified}>{p.name} · {p.email}{p.verified ? '' : ' · address not verified'}</option>{/each}</optgroup>{/if}
								</select>
							</label>
						{:else}
							{#if dirErr}<p class="note err" role="alert">{dirErr}</p>{/if}
							<label for="{id}-t">Add a group or person</label>
							<div class="typed">
								<input id="{id}-t" class="mono" placeholder="family, or robin@example.com" bind:value={typed} onkeydown={(e) => { if (e.key === 'Enter') { e.preventDefault(); addTyped(); } }} />
								<button type="button" class="btn" disabled={!typed.trim()} onclick={addTyped}>Add</button>
							</div>
							<p class="hint">A group’s name as {who} sends it, or a person’s email address.</p>
						{/if}
					</div>
				{/if}
				<label class="check"><input type="radio" name="{id}-who" checked={rule.anyone} onchange={() => (rule.anyone = true)} /> Anyone {who} lets sign in</label>
			</fieldset>
			{#if refused.length}
				<p class="note warn"><strong>Not verified in Pocket ID: {refused.slice(0, 5).map((p) => p.name).join(', ')}{refused.length > 5 ? `, ${refused.length - 5} more` : ''}.</strong> Signing in is refused until their email address is. {verifyHow}</p>
			{/if}
			<label class="check top"><input type="checkbox" bind:checked={rule.tell} /><span>Tell the app who signed in<br /><span class="hint">For apps that can take a login from a proxy. Then turn that on in the app too, so nobody signs in twice.</span></span></label>
			{#if rule.tell}
				<div class="in head">
					<label>Header with the username<input class="mono" bind:value={rule.header} /></label>
					<p class="hint">Also sent: <span class="mono">Remote-Email</span>, <span class="mono">Remote-Groups</span>. The same headers from a visitor are removed.</p>
				</div>
			{/if}
			<label>Paths that skip sign-in<input class="mono" placeholder="/api/webhook/*" bind:value={rule.skip} /><span class="hint">For an app’s own API or a mobile app that can’t open a sign-in page. Anyone who reaches the name can open these. Separate several with spaces.</span></label>
			{#if openPort}
				<p class="note warn"><strong>Port {openPort.port} is open on your network.</strong> Whoever uses it instead of the name skips the sign-in{rule.tell ? ', and can claim to be any user' : ''}.{#if openPort.stack}{' '}To close it, publish it as <span class="mono">127.0.0.1:{openPort.port}:…</span> in the stack’s compose file. <a href="/docker?stack={encodeURIComponent(openPort.stack)}">Open the stack {openPort.stack}</a>{/if}</p>
			{/if}
		{/if}
	{/if}
</div>

<style>
	.rule { display: flex; flex-direction: column; gap: 14px; padding: 14px; border: 1px solid var(--bd); border-radius: 10px; background: var(--sf); }
	fieldset { margin: 0; padding: 0; border: 0; display: flex; flex-direction: column; gap: 8px; min-width: 0; }
	legend { padding: 0 0 6px; font-size: 13px; font-weight: 500; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; min-width: 0; }
	label.check { flex-direction: row; align-items: center; gap: 10px; min-height: 28px; font-weight: 400; }
	label.check.strong { font-weight: 600; font-size: 14px; }
	label.check.top { align-items: flex-start; font-weight: 500; }
	label.check input { flex: none; min-height: 0; width: 18px; height: 18px; margin: 0; }
	.in { padding-left: 28px; display: flex; flex-direction: column; gap: 8px; }
	.head { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 12px; align-items: end; }
	.chips { display: flex; flex-wrap: wrap; gap: 8px; }
	.chip { display: inline-flex; align-items: center; gap: 6px; min-height: 44px; padding: 0 4px 0 12px; border-radius: 999px; background: var(--as); color: var(--at); font-size: 13px; overflow-wrap: anywhere; }
	.chip button { width: 36px; height: 36px; border: 0; border-radius: 50%; background: transparent; color: inherit; font: inherit; font-size: 16px; cursor: pointer; }
	.typed { display: flex; gap: 8px; }
	.typed input { flex: 1; }
	input, select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font: inherit; font-size: 13px; min-width: 0; }
	.btn { min-height: 44px; }
	.btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.hint { margin: 0; font-size: 12px; font-weight: 400; color: var(--mu); line-height: 1.5; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.warn a { color: inherit; text-decoration: underline; }
	.note.err { background: var(--es); color: var(--er); }
	@media (max-width: 760px) { .in { padding-left: 0; } }
</style>
