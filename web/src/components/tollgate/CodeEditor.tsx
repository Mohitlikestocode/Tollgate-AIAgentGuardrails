import { useMemo } from 'react';

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const TOK = /("[^"]*")|\b(\d+(?:\.\d+)?(?:ms|m|h)?)\b|\b(true|false|closed|open|redact|deny|allow|shadow)\b/g;
function tokens(code: string) {
  let out = '', last = 0, m: RegExpExecArray | null;
  TOK.lastIndex = 0;
  while ((m = TOK.exec(code))) {
    out += esc(code.slice(last, m.index));
    out += `<b class="${m[1] ? 's' : m[2] ? 'n' : 'v'}">${esc(m[0])}</b>`;
    last = m.index + m[0].length;
  }
  return out + esc(code.slice(last));
}
function hl(line: string) {
  const c = line.indexOf('#');
  const code = c >= 0 ? line.slice(0, c) : line, com = c >= 0 ? line.slice(c) : '';
  const k = /^(\s*-?\s*)([A-Za-z_][\w.]*)(:)(.*)$/.exec(code);
  let h = k ? `${esc(k[1]!)}<b class="k">${esc(k[2]!)}</b>:${tokens(k[4]!)}` : tokens(code);
  if (com) h += `<b class="c">${esc(com)}</b>`;
  return h || ' ';
}
/** Small YAML editor: textarea on top of a highlighted copy, with line numbers. No heavy editor dependency. */
export function CodeEditor({ value, onChange, issues = [] }: { value: string; onChange: (v: string) => void; issues?: { line: number; severity: string }[] }) {
  const lines = useMemo(() => value.split('\n'), [value]);
  const bad = new Map(issues.map(i => [i.line, i.severity]));
  return (
    <div className="ce">
      <div className="ce-gutter" aria-hidden="true">{lines.map((_, i) => <span key={i} className={bad.get(i + 1) ? `ce-${bad.get(i + 1)}` : ''}>{i + 1}</span>)}</div>
      <div className="ce-scroll"><div className="ce-inner">
        <pre aria-hidden="true">{lines.map((l, i) => <div key={i} className={bad.get(i + 1) ? 'ce-line-bad' : ''} dangerouslySetInnerHTML={{ __html: hl(l) }} />)}</pre>
        <textarea value={value} onChange={e => onChange(e.target.value)} spellCheck={false} wrap="off" aria-label="Rule file" />
      </div></div>
    </div>
  );
}
