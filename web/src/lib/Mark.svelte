<script>
	// The Packrat mark (brand pack v4, adopted 2026-12-07; source:
	// the brand pack, exported by dev/brand/export.py:
	// don't edit by hand). size is the height: the full mark from 40 px,
	// the small-size mark below that. Colors: the --mark-* tokens.
	let { size = 44 } = $props();
	const full = $derived(size >= 40);
</script>

{#if full}
<svg width={Math.round(size * 1.35)} height={size} viewBox="0 0 270 200" aria-hidden="true">
	<g fill="none" stroke-linecap="round" stroke-linejoin="round">
	<path d="M 80 102 V 32 A 7 7 0 0 1 87 25 H 165 V 47" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<line x1="93" y1="37" x2="122" y2="37" stroke-width="5.5" style="stroke: var(--mark-blue)"/>
	<line x1="145" y1="37" x2="154" y2="37" stroke-width="5.5" style="stroke: var(--mark-blue)"/>
	<line x1="80" y1="49" x2="152" y2="49" stroke-width="5.5" style="stroke: var(--mark-ink)"/>
	<line x1="93" y1="62" x2="122" y2="62" stroke-width="5.5" style="stroke: var(--mark-amber)"/>
	<line x1="80" y1="74" x2="133" y2="74" stroke-width="5.5" style="stroke: var(--mark-ink)"/>
	<path d="M 171 25 H 194 A 7 7 0 0 1 201 32 V 46" stroke-width="6.5" style="stroke: var(--mark-blue)"/>
	<circle cx="183" cy="39" r="4.5" style="fill: var(--mark-blue)"/>
	<line x1="126" y1="152" x2="147" y2="152" stroke-width="6" style="stroke: var(--mark-blue)"/>
	<path d="M 219 135 V 173 A 7 7 0 0 1 212 180 H 203" stroke-width="6.5" style="stroke: var(--mark-blue)"/>
	<line x1="208" y1="150" x2="208" y2="165" stroke-width="5.5" style="stroke: var(--mark-ink)"/>
	<line x1="194" y1="154" x2="194" y2="166" stroke-width="5.5" style="stroke: var(--mark-ink)"/>
	<path d="M 103 168 H 65 C 33 168, 22 136, 36 111 C 49 88, 56 69, 44 59" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<path d="M 65 154 C 44 154, 38 134, 49 114 C 57 100, 61 88, 59 79" stroke-width="6" style="stroke: var(--mark-ink)"/>
	<path d="M 65 154 C 65 107, 94 87, 148 88" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<path d="M 101 120 C 122 122, 130 144, 116 168 H 67 A 6.5 6.5 0 0 0 67 180 H 134 C 134 172, 126 168, 116 168" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<line x1="138" y1="168" x2="147" y2="168" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<path d="M 159 95 C 141 89, 139 62, 159 55 C 176 49, 188 61, 185 73" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<path d="M 157 71 C 164 62, 176 66, 174 79" stroke-width="6" style="stroke: var(--mark-amber)"/>
	<path d="M 185 65 C 193 48, 216 49, 223 64 C 228 75, 223 86, 215 90" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<path d="M 185 74 C 199 77, 215 89, 230 110" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<circle cx="235" cy="119" r="7.5" stroke-width="6" style="stroke: var(--mark-ink)"/>
	<path d="M 229 126 L 175 156" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	<circle cx="195" cy="101" r="4.5" style="fill: var(--mark-ink)"/>
	<line x1="178" y1="112" x2="213" y2="117" stroke-width="5" style="stroke: var(--mark-ink)"/>
	<line x1="176" y1="123" x2="213" y2="123" stroke-width="5" style="stroke: var(--mark-ink)"/>
	<line x1="230" y1="98" x2="244" y2="88" stroke-width="5" style="stroke: var(--mark-ink)"/>
	<line x1="237" y1="106" x2="247" y2="103" stroke-width="5" style="stroke: var(--mark-ink)"/>
	<path d="M 157 109 C 158 120, 164 129, 173 135" stroke-width="6.5" style="stroke: var(--mark-blue)"/>
	<line x1="184" y1="136" x2="195" y2="136" stroke-width="5.5" style="stroke: var(--mark-amber)"/>
	<path d="M 173 135 V 164 C 184 164, 192 170, 192 180 H 174 C 161 180, 154 169, 151 152" stroke-width="6.5" style="stroke: var(--mark-ink)"/>
	</g>
</svg>
{:else}
<svg width={size} height={size} viewBox="0 0 32 32" aria-hidden="true">
	<g fill="none" stroke-linecap="round" stroke-linejoin="round">
	<rect x="2.5" y="2.5" width="17" height="19" rx="2.5" stroke-width="2.5" style="stroke: var(--mark-ink)"/>
	<line x1="6.5" y1="7.5" x2="11" y2="7.5" stroke-width="2.5" style="stroke: var(--mark-blue)"/>
	<circle cx="15" cy="7.5" r="1.6" style="fill: var(--mark-blue)"/>
	<path d="M 29.5 25.5 C 26 19.5, 20.5 17, 15.5 17.5 C 10.5 18, 8 21.5, 8.5 25 C 9 28.5, 12 29.8, 16 29.5 C 21 29.2, 26.5 27.8, 29.5 25.5 Z" stroke-width="2.5" style="fill: var(--mark-paper); stroke: var(--mark-ink)"/>
	<circle cx="12" cy="15" r="4.6" stroke-width="2.5" style="fill: var(--mark-paper); stroke: var(--mark-ink)"/>
	<path d="M 10.4 16 C 10.2 14.3, 11.5 13.1, 13.2 13.5" stroke-width="2.2" style="stroke: var(--mark-amber)"/>
	<circle cx="20" cy="22.6" r="1.4" style="fill: var(--mark-ink)"/>
	</g>
</svg>
{/if}
