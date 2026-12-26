// The desktop's motion (owner, 2026-12-23): short and slight, so it shows
// where things come from and go to without making anyone wait. With
// "reduce motion" set in the system or browser there is none.
import { prefersReducedMotion } from 'svelte/motion';

const out = (t) => 1 - (1 - t) ** 3;

// Fade in from a little to the side (x, y in px) or a little smaller
// (scale); leaving is the same backwards, and quicker.
export function pop(node, { x = 0, y = 0, scale = 1, duration = 180, origin = '50% 50%' } = {}, { direction } = {}) {
	if (prefersReducedMotion.current) return { duration: 0 };
	return {
		duration: direction === 'out' ? duration * 0.7 : duration,
		easing: out,
		css: (t, u) => `opacity: ${t}; transform-origin: ${origin}; transform: translate(${x * u}px, ${y * u}px) scale(${scale + (1 - scale) * t})`
	};
}

// How far a window at box moves to shrink into the rail button at r (a
// DOMRect); without one, it shrinks where it is.
export function toRail(box, r) {
	if (!r) return { x: 0, y: 0 };
	return { x: Math.round(r.left + r.width / 2 - (box.x + box.w / 2)), y: Math.round(r.top + r.height / 2 - (box.y + box.h / 2)) };
}
