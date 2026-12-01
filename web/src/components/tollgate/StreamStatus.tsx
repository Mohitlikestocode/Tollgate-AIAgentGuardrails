import type { StreamState } from '../../lib/types';
const T: Record<StreamState, string> = { connecting: 'Connecting', live: 'Live', reconnecting: 'Live updates paused, reconnecting', stale: 'No updates for a minute. Showing the last known state.' };
export function StreamStatus({ state }: { state: StreamState }) { return <span className={`stream stream-${state}`} role="status"><i />{T[state]}</span>; }
