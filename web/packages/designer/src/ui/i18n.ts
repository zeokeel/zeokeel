import { useTranslation } from '@zeokeel/i18n'

/** useT：设计器文案（命名空间 designer.*，见 messages.ts；console 通过 features/modeling/i18n.ts 加入 i18n 实例）。 */
export function useT() {
  return useTranslation().t
}
