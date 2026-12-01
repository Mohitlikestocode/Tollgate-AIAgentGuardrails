import { flexRender, getCoreRowModel, getSortedRowModel, useReactTable, type ColumnDef, type SortingState } from '@tanstack/react-table';
import { useMemo, useState } from 'react';
import type { Decision, Disagreement } from '../../lib/types';
import { timeAgo } from '../../lib/format';
import { Pill, type Tone } from '../ui';

const tone: Record<Decision, Tone> = { allow: 'good', deny: 'bad', redact: 'warn', escalate: 'info' };
const word: Record<Decision, string> = { allow: 'Allowed', deny: 'Blocked', redact: 'Hidden', escalate: 'Needs approval' };

export function DisagreementTable({ rows }: { rows: Disagreement[] }) {
  const [sorting, setSorting] = useState<SortingState>([]);
  const columns = useMemo<ColumnDef<Disagreement>[]>(() => [
    { header: 'Agent', accessorKey: 'agent', cell: c => <span className="mono">{c.getValue<string>()}</span> },
    { header: 'What matched', accessorKey: 'what' },
    { header: 'Old rule', accessorKey: 'oldDecision', cell: c => <Pill tone={tone[c.getValue<Decision>()]}>{word[c.getValue<Decision>()]}</Pill> },
    { header: 'New rule', accessorKey: 'newDecision', cell: c => <Pill tone={tone[c.getValue<Decision>()]}>{word[c.getValue<Decision>()]}</Pill> },
    { header: 'When', accessorKey: 'ts', cell: c => <span className="muted">{timeAgo(c.getValue<string>())}</span> }
  ], []);
  const t = useReactTable({ data: rows, columns, state: { sorting }, onSortingChange: setSorting, getCoreRowModel: getCoreRowModel(), getSortedRowModel: getSortedRowModel() });
  return (
    <div className="tbl-wrap"><table className="tbl">
      <thead>{t.getHeaderGroups().map(hg => <tr key={hg.id}>{hg.headers.map(h => <th key={h.id} onClick={h.column.getToggleSortingHandler()} aria-sort={h.column.getIsSorted() === 'asc' ? 'ascending' : h.column.getIsSorted() === 'desc' ? 'descending' : 'none'}>{flexRender(h.column.columnDef.header, h.getContext())}{{ asc: ' ↑', desc: ' ↓' }[h.column.getIsSorted() as string] ?? ''}</th>)}</tr>)}</thead>
      <tbody>{t.getRowModel().rows.map(r => <tr key={r.id}>{r.getVisibleCells().map(c => <td key={c.id}>{flexRender(c.column.columnDef.cell, c.getContext())}</td>)}</tr>)}</tbody>
    </table></div>
  );
}
