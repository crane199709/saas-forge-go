import { createI18n } from 'vue-i18n'
import commonZhCN from './locales/common.zh-CN.json'
import platformZhCN from './locales/platform.zh-CN.json'
import tenantZhCN from './locales/tenant.zh-CN.json'

type LocaleTree = { [key: string]: string | LocaleTree }

function mergeLocale(base: LocaleTree, override: LocaleTree): LocaleTree {
  const result: LocaleTree = { ...base }
  for (const [key, value] of Object.entries(override)) {
    const existing = result[key]
    result[key] =
      existing && typeof existing === 'object' && typeof value === 'object'
        ? mergeLocale(existing, value)
        : value
  }
  return result
}

function buildI18n(override: LocaleTree) {
  // 第一期只有简体中文，但文案一律经 key 渲染，之后增加语言只需补语言包。
  return createI18n({
    legacy: false,
    locale: 'zh-CN',
    fallbackLocale: 'zh-CN',
    messages: { 'zh-CN': mergeLocale(commonZhCN, override) },
  })
}

export function createPlatformI18n() {
  return buildI18n(platformZhCN)
}

export function createTenantI18n() {
  return buildI18n(tenantZhCN)
}
