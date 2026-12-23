import { useEffect, useRef, useState } from 'react';
import { LaserFlow } from '../reactbits';

const reduce = typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

function hasWebGL() {
  try { const c = document.createElement('canvas'); return !!(c.getContext('webgl2') || c.getContext('webgl')); } catch { return false; }
}
const lowPower = typeof navigator !== 'undefined' && (navigator.hardwareConcurrency ?? 8) <= 4;

/** Hero beam. `surfaceId` is the element the beam lands on. Starts at the very top of the page. */
export function Laser({ surfaceId, hostId }: { surfaceId: string; hostId: string }) {
  const surface = useRef<{ current: HTMLElement | null }>({ current: null });
  const [w, setW] = useState(typeof window === 'undefined' ? 1280 : window.innerWidth);
  const [vis, setVis] = useState(true);
  const [color] = useState(() => ((location.hash || '').toLowerCase() === '#orange' ? '#E8400C' : '#3847ff'));
  useEffect(() => {
    surface.current.current = document.getElementById(surfaceId);
    const r = () => setW(window.innerWidth); window.addEventListener('resize', r);
    const host = document.getElementById(hostId);
    const io = host ? new IntersectionObserver(e => setVis(e[0].isIntersecting), { threshold: 0 }) : null;
    if (host && io) io.observe(host);
    return () => { window.removeEventListener('resize', r); io?.disconnect(); };
  }, [surfaceId, hostId]);
  const [gl] = useState(hasWebGL);
  if (!gl) return null;   // no WebGL: the dark hero stands on its own
  const mobile = w < 820;
  const bp = w >= 1100 ? 0.62 : w >= 820 ? 0.8 : 0.96;
  return (
    <LaserFlow surfaceRef={surface.current} beamPosition={bp} color={color}
      intensity={mobile ? 1.4 : 1.8} flare={1.5} spread={mobile ? 1 : 1.5} spill={1} fog={0.2} dust={mobile ? 0.8 : 1.6}
      beamWidth={mobile ? 1 : 1.5} streaks={1.5} dots={1} pulse={1.5} speed={1.5} seed={3}
      mouseInteraction={!mobile} intro={!reduce && (location.hash || '').toLowerCase() !== '#nointro'} paused={reduce || !vis}
      dpr={lowPower ? 1 : Math.min(window.devicePixelRatio || 1, mobile ? 1.5 : 2)} />
  );
}
