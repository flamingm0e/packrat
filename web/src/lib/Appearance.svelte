<script>
	// System › Appearance (owner, 2026-12-11; design SystemAppearance.dc.html):
	// the default theme (the login page, and browsers that haven't picked
	// their own) and the fonts for everyone, saved in packrat.toml.
	import { api } from './api.js';
	import { themes, fontPairs, swatch, applyDefault, applyFonts } from './theme.js';

	// onchange: told the saved theme and fonts (the System page's list line)
	let { onchange = () => {} } = $props();
	let host = $state(''), saved = $state(null), theme = $state(''), fonts = $state(''), busy = $state(false), note = $state(''), err = $state('');
	$effect(() => {
		api.authState().then((a) => { host = a.hostname; saved = { theme: a.theme, fonts: a.fonts }; theme = a.theme; fonts = a.fonts; }).catch((e) => (err = e.message));
	});
	const changed = $derived(saved && (theme !== saved.theme || fonts !== saved.fonts));
	const label = (id) => themes.find((t) => t.id === id)?.label ?? id;
	const pair = $derived(fontPairs.find((f) => f.id === fonts) ?? fontPairs[0]);

	async function save() {
		busy = true; note = ''; err = '';
		try {
			saved = await api.setAppearance(theme, fonts);
			applyDefault(saved.theme);
			applyFonts(saved.fonts);
			onchange({ theme: saved.theme, fonts: saved.fonts });
			note = `Saved. Browsers that haven't picked a theme use ${label(saved.theme)} now.`;
		} catch (e) {
			err = e.message;
		} finally {
			busy = false;
		}
	}
</script>

<section aria-labelledby="ap-h" class="card ap">
	<div>
		<div class="dhead"><div><div class="kind">For everyone</div><h2 id="ap-h">Appearance</h2></div></div>
		<p class="lead">The look of the login page, and of every browser that hasn't picked its own theme. Anyone can still pick a theme for their own browser with <strong>Theme</strong> at the bottom of the side nav. Fonts apply to everyone.</p>
	</div>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	{#if saved}
		<div class="split">
			<div class="choices">
				<fieldset>
					<legend>Default theme</legend>
					<div class="themes">
						{#each themes as t (t.id)}
							<button class="tile" aria-pressed={theme === t.id} onclick={() => { theme = t.id; note = ''; }}>
								<span class="sw" aria-hidden="true" style={swatch(t.id)}></span>
								<span class="tl">{t.label}{#if t.id === 'aurora'}<span class="tag">default</span>{/if}</span>
							</button>
						{/each}
					</div>
					<p class="small muted hint">High contrast keeps text at 7:1 or more against its surfaces, for low vision and bright rooms.</p>
				</fieldset>
				<fieldset>
					<legend>Fonts</legend>
					<div class="fonts">
						{#each fontPairs as f (f.id)}
							<button class="tile font" aria-pressed={fonts === f.id} onclick={() => { fonts = f.id; note = ''; }}>
								<span class="small muted fl"><span>{f.label}</span>{#if f.note}<span>{f.note}</span>{/if}</span>
								<span class="fs" style="font-family: {f.sans}, system-ui, sans-serif">Pools, shares and backups</span>
								<span class="fm" style="font-family: {f.mono}, ui-monospace, monospace">zpool scrub NASPool · 42%</span>
							</button>
						{/each}
					</div>
				</fieldset>
				<div class="row actions">
					<button class="primary" disabled={!changed || busy} onclick={save}>{busy ? 'Saving…' : 'Save'}</button>
					{#if note}<span class="small ok-text" role="status">{note}</span>{/if}
					<span class="mono small muted spacer">pkr system set --theme {theme} --fonts {fonts}</span>
				</div>
			</div>
			<div class="pv">
				<span class="small muted">The login page with these</span>
				<div class="stage" data-theme={theme} data-fonts={fonts} style="--pv-sans: {pair.sans}; --pv-mono: {pair.mono}">
					<div class="pcard">
						<div class="pt">packrat</div>
						<div class="pm">{host}</div>
						<div class="pf">admin</div>
						<div class="pf">••••••••••</div>
						<div class="pb">Log in</div>
					</div>
				</div>
			</div>
		</div>
	{/if}
</section>

<style>
	.ap { display: flex; flex-direction: column; gap: 16px; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.lead { margin: 6px 0 0; font-size: 13px; color: var(--t2); line-height: 1.5; max-width: 760px; }
	.split { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.choices { flex: 2 1 480px; min-width: 0; display: flex; flex-direction: column; gap: 18px; }
	fieldset { margin: 0; padding: 0; border: 0; min-width: 0; }
	legend { padding: 0; margin-bottom: 10px; font-size: 14px; font-weight: 600; }
	.themes { display: grid; grid-template-columns: repeat(auto-fill, minmax(128px, 1fr)); gap: 10px; }
	.fonts { display: grid; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); gap: 10px; }
	.tile { display: flex; flex-direction: column; padding: 0; overflow: hidden; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.tile[aria-pressed='true'] { border-color: var(--ac); box-shadow: 0 0 0 2px var(--ac); }
	.sw { display: block; height: 56px; }
	.tl { display: flex; align-items: center; gap: 6px; padding: 8px 10px; font-weight: 500; min-height: 36px; }
	.tag { font-size: 11px; font-weight: 400; padding: 1px 6px; border-radius: 999px; background: var(--sb); color: var(--mu); }
	.hint { margin: 8px 0 0; }
	.font { padding: 12px 14px; gap: 6px; }
	.fl { display: flex; flex-wrap: wrap; gap: 2px 8px; justify-content: space-between; }
	.fl > span:last-child:not(:first-child) { white-space: nowrap; }
	.fs { font-size: 17px; font-weight: 600; }
	.fm { font-size: 12px; color: var(--t2); }
	.actions { gap: 10px; flex-wrap: wrap; }
	.primary { min-height: 44px; padding: 0 18px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.ok-text { color: var(--ok); }
	.pv { flex: 1 1 280px; min-width: 0; display: flex; flex-direction: column; gap: 8px; }
	/* the preview takes the picked theme's own tokens (data-theme on it) */
	.stage { position: relative; overflow: hidden; height: 320px; border-radius: 12px; border: 1px solid var(--bd); display: flex; align-items: center; justify-content: center;
		background: radial-gradient(circle at 25% 30%, color-mix(in srgb, var(--glow-1) calc(var(--login-glow-o) * 100%), transparent), transparent 55%),
			radial-gradient(circle at 80% 75%, color-mix(in srgb, var(--glow-2) calc(var(--login-glow-o) * 100%), transparent), transparent 55%), var(--login-base); }
	.pcard { width: 220px; padding: 22px; border-radius: 14px; display: flex; flex-direction: column; gap: 10px; background: var(--login-card); border: 1px solid var(--login-border); box-shadow: var(--login-shadow); color: var(--login-text); font-family: var(--pv-sans), system-ui, sans-serif; backdrop-filter: var(--blur); }
	.pt { font-size: 20px; font-weight: 700; letter-spacing: -0.02em; color: var(--login-word); }
	.pm { font-family: var(--pv-mono), ui-monospace, monospace; font-size: 12px; color: var(--login-text-2); }
	.pf { height: 36px; border-radius: 8px; display: flex; align-items: center; padding: 0 10px; font-size: 13px; background: var(--login-field); border: 1px solid var(--login-field-b); }
	.pb { height: 40px; border-radius: 999px; display: flex; align-items: center; justify-content: center; font-weight: 600; background: var(--login-btn); color: var(--login-btn-text); box-shadow: var(--login-btn-shadow); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; }
	.note.err { background: var(--es); color: var(--er); }
</style>
