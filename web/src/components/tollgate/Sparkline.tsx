export function Sparkline({ data, marker, height = 120, label }: { data: number[]; marker?: number; height?: number; label: string }) {
  const w = 560, pad = 12; const max = Math.max(...data) * 1.1, min = 0;
  const x = (i: number) => pad + (i / (data.length - 1)) * (w - pad * 2);
  const y = (v: number) => height - pad - ((v - min) / (max - min)) * (height - pad * 2);
  const line = data.map((v, i) => `${i ? 'L' : 'M'}${x(i).toFixed(1)},${y(v).toFixed(1)}`).join(' ');
  const area = `${line} L${x(data.length - 1)},${height - pad} L${x(0)},${height - pad} Z`;
  return (
    <div className="spark-wrap">
    <svg className="spark" style={{ height }} viewBox={`0 0 ${w} ${height}`} role="img" aria-label={label} preserveAspectRatio="none">
      {[0.25, 0.5, 0.75].map(t => <line key={t} x1={pad} x2={w - pad} y1={pad + t * (height - pad * 2)} y2={pad + t * (height - pad * 2)} className="spark-grid" />)}
      <path d={area} className="spark-area" /><path d={line} className="spark-line" />
      <span className="spark-dot" style={{ left: `${(x(data.length - 1) / w) * 100}%`, top: y(data[data.length - 1]) }} />
    {marker !== undefined && <><line x1={x(marker)} x2={x(marker)} y1={pad} y2={height - pad} className="spark-marker" /></>}
    </svg>
    {marker !== undefined && <span className="spark-label" style={{ left: `calc(${(x(marker) / w) * 100}% + 8px)` }}>rule changed</span>}
    </div>
  );
}
