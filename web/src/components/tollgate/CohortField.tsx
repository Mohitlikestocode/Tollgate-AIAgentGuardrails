import { useEffect, useRef, useState } from 'react';
import { filledCells, rowsFor } from '../../lib/cohort';

const CELL = 12;
/** The signature element. One dot per group of agents. Filled = using the new rule, ring = watching only. */
export function CohortField({ percent, shadow = true, bad = false, height = 180, label }: { percent: number; shadow?: boolean; bad?: boolean; height?: number; label?: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const [cols, setCols] = useState(40);
  useEffect(() => {
    const el = ref.current; if (!el) return;
    const ro = new ResizeObserver(() => setCols(Math.max(1, Math.floor(el.clientWidth / CELL))));
    ro.observe(el); setCols(Math.max(1, Math.floor(el.clientWidth / CELL))); return () => ro.disconnect();
  }, []);
  const rows = Math.max(1, Math.floor(height / CELL));
  const { fullRows, remainder } = rowsFor(filledCells(percent, cols * rows), cols);
  return (
    <div ref={ref} className={`field ${bad ? 'field-bad' : ''}`} style={{ height }} role="img" aria-label={label ?? `${percent}% of agents use the new rule`}>
      <i className="f-base" />
      <i className="f-ring" style={{ opacity: shadow ? 0.5 : 0 }} />
      <i className="f-full" style={{ height: fullRows * CELL }} />
      <i className="f-part" style={{ top: fullRows * CELL, height: remainder ? CELL : 0, width: remainder * CELL }} />
    </div>
  );
}
export function FieldLegend() {
  return (
    <div className="legend">
      <span><b className="lg-on" />Using the new rule</span>
      <span><b className="lg-ring" />Watching only, not blocking</span>
      <span><b className="lg-off" />Not reached yet</span>
    </div>
  );
}
