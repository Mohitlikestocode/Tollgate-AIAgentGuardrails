export type DiffLine = { kind: 'same' | 'add' | 'del'; text: string; a?: number; b?: number };

/** Small line diff (longest common subsequence). Good enough for policy files under a few hundred lines. */
export function diffLines(a: string, b: string): DiffLine[] {
  const x = a.split('\n'), y = b.split('\n');
  const dp: number[][] = Array.from({ length: x.length + 1 }, () => new Array(y.length + 1).fill(0));
  for (let i = x.length - 1; i >= 0; i--)
    for (let j = y.length - 1; j >= 0; j--)
      dp[i][j] = x[i] === y[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
  const out: DiffLine[] = [];
  let i = 0, j = 0;
  while (i < x.length && j < y.length) {
    if (x[i] === y[j]) { out.push({ kind: 'same', text: x[i], a: i + 1, b: j + 1 }); i++; j++; }
    else if (dp[i + 1][j] >= dp[i][j + 1]) { out.push({ kind: 'del', text: x[i], a: i + 1 }); i++; }
    else { out.push({ kind: 'add', text: y[j], b: j + 1 }); j++; }
  }
  while (i < x.length) { out.push({ kind: 'del', text: x[i], a: i + 1 }); i++; }
  while (j < y.length) { out.push({ kind: 'add', text: y[j], b: j + 1 }); j++; }
  return out;
}
