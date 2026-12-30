// whole reads a whole number typed in a text field: all of it, or null
// ("20.5" and "1500x" are not 20 and 1500, #444).
export const whole = (s) => (/^\d+$/.test(`${s ?? ''}`.trim()) ? Number(s) : null);

// vlanID is a VLAN ID from 1 to 4094, or null.
export const vlanID = (s) => { const n = whole(s); return n >= 1 && n <= 4094 ? n : null; };

// mtuOf is the MTU to ask for: 0 when empty (automatic), -1 when it isn't a
// whole number, which the NAS refuses with the range allowed.
export const mtuOf = (s) => (`${s ?? ''}`.trim() ? (whole(s) || -1) : 0);
