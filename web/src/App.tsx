import { Suspense } from 'react';
import { Navigate, Route, Routes } from 'react-router-dom';
import { MarketingLayout } from './layouts/MarketingLayout';
import { ConsoleLayout } from './layouts/ConsoleLayout';
import { config } from './config';
import Landing from './pages/marketing/Landing';
import Docs from './pages/marketing/Docs';
import Changelog from './pages/marketing/Changelog';
import ComingSoon from './pages/marketing/ComingSoon';
import Rollouts from './pages/console/Rollouts';
import RolloutDetail from './pages/console/RolloutDetail';
import Policies from './pages/console/Policies';
import PolicyDetail from './pages/console/PolicyDetail';
import Insights from './pages/console/Insights';
import IncidentDetail from './pages/console/IncidentDetail';
import Agents from './pages/console/Agents';
import Audit from './pages/console/Audit';
import Settings from './pages/console/Settings';
import HomePage from './pages/console/Home';
import Login from './pages/Login';

const consoleRoutes = (
  <>
    <Route index element={<Navigate to="home" replace />} />
    <Route path="home" element={<HomePage />} />
    <Route path="rollouts" element={<Rollouts />} />
    <Route path="rollouts/:id" element={<RolloutDetail />} />
    <Route path="policies" element={<Policies />} />
    <Route path="policies/:key" element={<PolicyDetail />} />
    <Route path="insights" element={<Insights />} />
    <Route path="insights/:id" element={<IncidentDetail />} />
    <Route path="agents" element={<Agents />} />
    <Route path="audit" element={<Audit />} />
    <Route path="settings" element={<Settings />} />
  </>
);
const gated = (open: boolean, what: string, el: JSX.Element) => (open ? el : <ComingSoon what={what} />);

export default function App() {
  return (
    <Suspense fallback={null}>
      <Routes>
        <Route element={<MarketingLayout />}>
          <Route path="/" element={<Landing />} />
          <Route path="/docs" element={gated(config.open.docs, 'The docs site', <Docs />)} />
          <Route path="/changelog" element={gated(config.open.changelog, 'The changelog', <Changelog />)} />
          <Route path="/pricing" element={<ComingSoon what="Pricing" />} />
          <Route path="/blog" element={<ComingSoon what="The blog" />} />
          <Route path="/security" element={<ComingSoon what="The security page" />} />
          <Route path="*" element={<ComingSoon what="That page" />} />
        </Route>
        <Route path="/login" element={<Login />} />
        {/* Console on example data. Always available at /demo. */}
        <Route path="/demo" element={<ConsoleLayout base="/demo" demo />}>{consoleRoutes}</Route>
        {/* The real console. Closed until config.open.app is true. */}
        <Route path="/app" element={config.open.app ? <ConsoleLayout base="/app" demo={false} /> : <MarketingLayout />}>
          {config.open.app ? consoleRoutes : <Route path="*" element={<ComingSoon what="The hosted console" />} />}
        </Route>
      </Routes>
    </Suspense>
  );
}
