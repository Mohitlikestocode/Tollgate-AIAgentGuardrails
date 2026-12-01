import { useState } from 'react';
import { BellToggle } from '../reactbits';
import { Headline, Eyebrow } from './Headline';

/** Early access. The toggle is wired to onSubscribe. Backend: POST /v1/early-access { email } (see HANDOFF.md). */
export function EarlyAccess({ onSubscribe }: { onSubscribe?: (email: string) => Promise<void> | void }) {
  const [email, setEmail] = useState('');
  const [on, setOn] = useState(false);
  const [err, setErr] = useState('');
  const toggle = async (pressed: boolean) => {
    if (pressed) {
      if (!/^\S+@\S+\.\S+$/.test(email)) { setErr('Enter your email first.'); setOn(false); return; }
      setErr(''); try { await onSubscribe?.(email); setOn(true); } catch { setErr('Could not save that. Try again.'); setOn(false); }
    } else setOn(false);
  };
  return (
    <section className="early" id="early-access">
      <div className="early-copy"><Eyebrow>Early access</Eyebrow><Headline a="Hosted Tollgate is coming." b="Get one email when it opens." size="md" /></div>
      <form className="early-form" onSubmit={e => e.preventDefault()}>
        <label className="sr-only" htmlFor="ea-email">Email</label>
        <input id="ea-email" type="email" placeholder="you@company.com" value={email} onChange={e => setEmail(e.target.value)} autoComplete="email" aria-invalid={!!err} />
        <BellToggle pressed={on} onChange={toggle} offLabel="Notify me" onLabel="You'll be notified" color="#F2F4F8" background="#0B0D12" onColor="#0B0D12" onBackground="#D9DEFF" size="md" radius={26} badge={false} waves />
        {err && <span className="early-err" role="alert">{err}</span>}
      </form>
    </section>
  );
}
