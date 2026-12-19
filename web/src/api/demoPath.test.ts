import { describe, expect, it } from 'vitest';
import { isDemoLocation } from './demoPath';

describe('isDemoLocation', () => {
  it('knows the demo pages from the real console', () => {
    for (const p of ['/demo', '/demo/home', '/demo/rollouts/ro_1']) expect(isDemoLocation({ pathname: p, hash: '' })).toBe(true);
    for (const p of ['/', '/app/home', '/demonstration', '/docs']) expect(isDemoLocation({ pathname: p, hash: '' })).toBe(false);
  });
  it('reads the path after the # in the hash build', () => {
    expect(isDemoLocation({ pathname: '/index.html', hash: '#/demo/home' })).toBe(true);
    expect(isDemoLocation({ pathname: '/index.html', hash: '#/app/home' })).toBe(false);
  });
});
