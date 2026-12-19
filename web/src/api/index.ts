import { config } from '../config';
import type { TollgateApi } from './client';
import { mockApi } from './mock';
import { liveApi } from './live';
import { isDemoLocation } from './demoPath';

const real: TollgateApi = config.apiMode === 'live' ? liveApi : mockApi;

/** The pages under /demo always show example data, also in a build that talks to a real backend. So the source is
    chosen at each call, from the page the call is made on. */
export const api: TollgateApi = new Proxy({} as TollgateApi, {
  get: (_, name) => (isDemoLocation(window.location) ? mockApi : real)[name as keyof TollgateApi]
});
