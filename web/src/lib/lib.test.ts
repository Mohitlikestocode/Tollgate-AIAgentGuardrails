import { describe, it, expect } from 'vitest';
import { diffLines } from './diff';
import { filledCells, rowsFor } from './cohort';
import { timeAgo } from './format';

describe('diffLines', () => {
  it('marks added and removed lines', () => {
    const d = diffLines('a\nb\nc', 'a\nc\nd');
    expect(d.filter(l => l.kind === 'del').map(l => l.text)).toEqual(['b']);
    expect(d.filter(l => l.kind === 'add').map(l => l.text)).toEqual(['d']);
  });
  it('is empty-safe', () => { expect(diffLines('', '').length).toBe(1); });
});
describe('cohort', () => {
  it('never shows zero cells for a non-zero percent', () => { expect(filledCells(1, 10)).toBe(1); });
  it('fills all cells at 100', () => { expect(filledCells(100, 870)).toBe(870); });
  it('splits rows', () => { expect(rowsFor(130, 50)).toEqual({ fullRows: 2, remainder: 30 }); });
});
describe('timeAgo', () => {
  it('formats minutes', () => { const now = Date.now(); expect(timeAgo(new Date(now - 5 * 60000).toISOString(), now)).toBe('5 min ago'); });
});
