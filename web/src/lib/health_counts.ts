// How many systems read each health (#1832): many systems are counted, never
// rolled into one health of their own (#4173). Pure.
const ORDER = ["healthy", "degraded", "outage"];

export function healthCounts(healths: readonly string[]): { health: string; count: number }[] {
  const by = new Map<string, number>();
  for (const h of healths) by.set(h, (by.get(h) ?? 0) + 1);
  const rank = (h: string) => (ORDER.indexOf(h) + 1 || ORDER.length + 1);
  return [...by].map(([health, count]) => ({ health, count })).sort((a, b) => rank(a.health) - rank(b.health) || a.health.localeCompare(b.health));
}
