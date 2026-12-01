import { BlurText } from '../reactbits';
/** Two-tone headline: first line bright, second line muted. Each line blurs in word by word when scrolled into view. */
export function Headline({ a, b, as: Tag = 'h2', size = 'lg', align = 'left' }: { a: string; b?: string; as?: 'h1' | 'h2'; size?: 'xl' | 'lg' | 'md'; align?: 'left' | 'center' }) {
  return (
    <Tag className={`hl hl-${size} hl-${align}`} aria-label={b ? `${a} ${b}` : a}>
      <span className="hl-a" aria-hidden="true"><BlurText text={a} delay={60} stepDuration={0.3} animateBy="words" /></span>
      {b && <span className="hl-b" aria-hidden="true"><BlurText text={b} delay={60} stepDuration={0.3} animateBy="words" /></span>}
    </Tag>
  );
}
export function Eyebrow({ children }: { children: string }) { return <span className="eyebrow-mono">{children}</span>; }
