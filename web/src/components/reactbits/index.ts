/* Typed entry for the React Bits components (they are plain JS with loose props).
   Keep the license notices in the source files. React Bits: MIT + Commons Clause. */
import type { ComponentType } from 'react';
import LaserFlowJs from './LaserFlow';
import BlurTextJs from './BlurText';
import ScrollRevealJs from './ScrollReveal';
import GradientTextJs from './GradientText';
import CountUpJs from './CountUp';
import StarBorderJs from './StarBorder';
import SpotlightCardJs from './SpotlightCard';
import BellToggleJs from './BellToggle';
import ClickSparkJs from './ClickSpark';

type Any = ComponentType<any>;
export const LaserFlow = LaserFlowJs as unknown as Any;
export const BlurText = BlurTextJs as unknown as Any;
export const ScrollReveal = ScrollRevealJs as unknown as Any;
export const GradientText = GradientTextJs as unknown as Any;
export const CountUp = CountUpJs as unknown as Any;
export const StarBorder = StarBorderJs as unknown as Any;
export const SpotlightCard = SpotlightCardJs as unknown as Any;
export const BellToggle = BellToggleJs as unknown as Any;
export const ClickSpark = ClickSparkJs as unknown as Any;
