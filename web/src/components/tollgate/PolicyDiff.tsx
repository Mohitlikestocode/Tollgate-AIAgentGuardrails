import { useMemo } from 'react';
import { diffLines } from '../../lib/diff';
export function PolicyDiff({ before, after }: { before: string; after: string }) {
  const lines = useMemo(() => diffLines(before, after), [before, after]);
  const changed = lines.filter(l => l.kind !== 'same').length;
  return (
    <div className="diff" role="region" aria-label="Changes against the live version">
      <div className="diff-head">{changed === 0 ? 'No changes against the live version.' : `${lines.filter(l => l.kind === 'add').length} added, ${lines.filter(l => l.kind === 'del').length} removed`}</div>
      <pre>{lines.map((l, i) => <div key={i} className={`dl dl-${l.kind}`}><span className="dn">{l.a ?? ''}</span><span className="dn">{l.b ?? ''}</span><span className="dm">{l.kind === 'add' ? '+' : l.kind === 'del' ? '-' : ' '}</span><code>{l.text || ' '}</code></div>)}</pre>
    </div>
  );
}
