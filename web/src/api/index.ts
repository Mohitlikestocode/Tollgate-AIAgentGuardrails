import { config } from '../config';
import { mockApi } from './mock';
import { liveApi } from './live';
export const api = config.apiMode === 'live' ? liveApi : mockApi;
