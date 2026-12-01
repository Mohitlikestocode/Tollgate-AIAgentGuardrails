/** Cohort bucketing used by the whole product: hash(policy_key + agent_id) mod 10000.
    The frontend never computes real buckets. It only draws how many of N cells are filled. */
export function filledCells(percent: number, totalCells: number): number {
  if (percent <= 0) return 0;
  const n = Math.round((percent / 100) * totalCells);
  return Math.min(totalCells, Math.max(1, n));
}
export function rowsFor(filled: number, cols: number): { fullRows: number; remainder: number } {
  return { fullRows: Math.floor(filled / cols), remainder: filled % cols };
}
