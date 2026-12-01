import type { RolloutStep, RolloutStatus } from '../../lib/types';
import { stepLabel } from '../../lib/format';
export function StageTrack({ steps, index, status }: { steps: RolloutStep[]; index: number; status: RolloutStatus }) {
  const failed = status === 'rolled_back';
  return (
    <ol className="track">
      {steps.map((s, i) => {
        const cls = failed ? (i === index ? 'bad' : i < index ? 'done' : '') : status === 'completed' ? 'done' : i < index ? 'done' : i === index ? 'now' : '';
        return <li key={String(s)} className={cls} aria-current={i === index ? 'step' : undefined}>{stepLabel(s)}</li>;
      })}
    </ol>
  );
}
