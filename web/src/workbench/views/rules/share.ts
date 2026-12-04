import type { TFunction } from 'i18next'
import type { InterceptRule } from '@/types'
import type { RuleImportItem } from '@/lib/bridge'

const SHARE_ERROR_CODES = [
  'rule_bundle_invalid',
  'rule_bundle_too_new',
  'rule_bundle_too_large',
  'rule_share_code_invalid',
  'rule_import_empty',
  'rule_import_rejected',
  'rule_export_empty',
]

/** 把后端的稳定错误代码换成界面文案；未知错误原样附上。 */
export function shareError(t: TFunction, err: unknown): string {
  const message = err instanceof Error ? err.message : String(err)
  const code = message.split(':')[0]
  return SHARE_ERROR_CODES.includes(code)
    ? t(`rules.share.error.${code}`)
    : t('rules.share.error.unknown', { message })
}

/** 文件名去掉各平台不允许的字符，空名用 sniffy-rules。 */
export function ruleBundleFileName(name: string): string {
  const base = [...name]
    .map(c => (c < ' ' || '\\/:*?"<>|'.includes(c) ? '-' : c))
    .join('')
    .trim()
    .replace(/^\.+/, '')
  return `${base || 'sniffy-rules'}.sniffy-rules.json`
}

/** 包里的规则补齐成 InterceptRule，供列表沿用规则页的条件摘要。 */
export function sharedToIntercept(item: RuleImportItem): InterceptRule {
  return {
    ...item.rule,
    id: '',
    enabled: false,
    logicOperator: item.rule.logicOperator ?? 'AND',
    createdAt: '',
    updatedAt: '',
  }
}

/** 与 internal/service.normalizeTags 的上限一致。 */
const MAX_TAGS = 20
const MAX_TAG_CHARS = 50

/** 追加标签：去掉首尾空白，不区分大小写去重，超出个数时忽略。 */
export function addTags(tags: string[], input: string): string[] {
  const out = [...tags]
  for (const raw of input.split(/[,，]/)) {
    const tag = raw.trim().slice(0, MAX_TAG_CHARS)
    if (!tag || out.length >= MAX_TAGS) continue
    if (out.some(t => t.toLowerCase() === tag.toLowerCase())) continue
    out.push(tag)
  }
  return out
}
