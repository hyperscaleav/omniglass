// The browser holds whole numbers exactly only up to this. A larger one
// changes as it is read, so typed text that names one is refused before it is
// turned into a number and sent (#4386). Every whole number field asks here.
export const LARGEST_WHOLE = Number.MAX_SAFE_INTEGER;

export const TOO_LARGE = `Too large to hold exactly. Use a number from -${LARGEST_WHOLE} to ${LARGEST_WHOLE}.`;

// tooLarge reports text naming a number past the limit. Text that is no number
// is not too large: the caller has its own words for it.
export const tooLarge = (text: string): boolean => Math.abs(Number(text)) > LARGEST_WHOLE;

// isWhole reports text naming a whole number. It reads the digits, because
// Number() rounds 1.0000000000000000001 to 1.
export function isWhole(text: string): boolean {
  if (!Number.isInteger(Number(text))) return false;
  const m = /^[+-]?(\d*)(?:\.(\d*))?(?:e([+-]?\d+))?$/i.exec(text.trim());
  if (!m) return true; // 0x1f and the like, whole by their shape
  const [, int, fraction = "", exponent = "0"] = m;
  return /^0*$/.test((int + fraction).slice(Math.max(0, int.length + Number(exponent))));
}

// jsonTooLarge reports a number past the limit anywhere in a JSON text, which
// must already parse. It reads the text, since JSON.parse changes such a number
// without a word. Strings are matched first and passed over, so their digits
// are never read as numbers.
export function jsonTooLarge(text: string): boolean {
  for (const [token] of text.matchAll(/"[^"\\]*(?:\\.[^"\\]*)*"|-?\d+(?:\.\d+)?(?:e[+-]?\d+)?/gi)) {
    if (token[0] !== '"' && tooLarge(token)) return true;
  }
  return false;
}
