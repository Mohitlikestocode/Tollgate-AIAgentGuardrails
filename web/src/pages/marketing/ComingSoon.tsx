import { EarlyAccess } from '../../components/marketing/EarlyAccess';
import { Headline, Eyebrow } from '../../components/marketing/Headline';
import { ButtonLink } from '../../components/ui';
export default function ComingSoon({ what }: { what: string }) {
  return (<div className="m-wrap soon"><Eyebrow>Coming soon</Eyebrow><Headline as="h1" size="lg" a={`${what} is not open yet.`} b="Here is what is." /><div className="soon-links"><ButtonLink to="/demo" variant="primary">Try the live demo</ButtonLink><ButtonLink to="/docs">Read the docs</ButtonLink></div><EarlyAccess /></div>);
}
