/** True on the /demo pages. The hash build (VITE_ROUTER=hash) keeps the path after the #. */
export function isDemoLocation(loc: { pathname: string; hash: string }): boolean {
  const path = loc.hash.startsWith('#/') ? loc.hash.slice(1) : loc.pathname;
  return path === '/demo' || path.startsWith('/demo/');
}
