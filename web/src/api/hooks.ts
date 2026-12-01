import { useCallback, useEffect, useRef, useState } from 'react';
import { api } from './index';
import type { Rollout, RolloutStreamEvent, StreamState } from '../lib/types';

export interface Async<T> { data: T | null; error: Error | null; loading: boolean; reload: () => void }

/** Minimal data hook. Swap for TanStack Query later if you want caching. */
export function useAsync<T>(fn: () => Promise<T>, deps: unknown[]): Async<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [loading, setLoading] = useState(true);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    let live = true; setLoading(true);
    fn().then(d => { if (live) { setData(d); setError(null); } }).catch(e => live && setError(e)).finally(() => live && setLoading(false));
    return () => { live = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick]);
  return { data, error, loading, reload: useCallback(() => setTick(t => t + 1), []) };
}

/** Live rollout: snapshot first, then deltas. Marks the stream stale if no ping or delta arrives for 60 s. */
export function useRolloutStream(id: string) {
  const [rollout, setRollout] = useState<Rollout | null>(null);
  const [state, setState] = useState<StreamState>('connecting');
  const last = useRef(Date.now());
  useEffect(() => {
    setRollout(null); setState('connecting'); last.current = Date.now();
    const off = api.watchRollout(id, (e: RolloutStreamEvent) => {
      last.current = Date.now();
      if (e.type === 'snapshot') setRollout(e.rollout);
      else if (e.type === 'delta') setRollout(r => (r ? { ...r, ...e.rollout } : r));
      else if (e.type === 'reset') api.getRollout(id).then(setRollout);
    }, s => setState(s));
    const stale = setInterval(() => { if (Date.now() - last.current > 60_000) setState('stale'); }, 5000);
    return () => { off(); clearInterval(stale); };
  }, [id]);
  return { rollout, setRollout, state };
}
