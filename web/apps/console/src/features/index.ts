import { type CollectedFeatures, collectFeatures } from './registry.ts'
import type { FeatureModule } from './types.ts'

/** 自动收集 features/<名>/routes.tsx（约定见 features/README.md）。 */
export const routeModules = import.meta.glob<FeatureModule>('./*/routes.tsx', { eager: true })

export type { CollectedFeatures }
export const features = collectFeatures(routeModules)
