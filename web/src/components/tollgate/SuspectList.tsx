import type { Suspect } from '../../lib/types';
import { timeAgo } from '../../lib/format';
export function SuspectList({ suspects, onOpen }: { suspects: Suspect[]; onOpen?: (s: Suspect) => void }) {
  return (
    <ol className="suspects">
      {suspects.map((s, i) => (
        <li key={s.changeId} className="sus">
          <span className="rank mono">{i + 1}</span>
          <div className="sus-t"><b>{s.label}</b><span>{s.reason}</span><span className="muted">Changed {timeAgo(s.changedAt)}</span></div>
          <div className="sus-score"><div className="bar" role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(s.score * 100)} aria-label={`Likelihood ${Math.round(s.score * 100)} percent`}><i className={i === 0 ? 'top' : ''} style={{ width: `${s.score * 100}%` }} /></div><span className="mono">{Math.round(s.score * 100)}%</span></div>
          {onOpen && <button className="link" onClick={() => onOpen(s)}>Open</button>}
        </li>
      ))}
    </ol>
  );
}
