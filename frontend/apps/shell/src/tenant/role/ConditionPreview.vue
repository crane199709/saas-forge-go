<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ErrorAlert, useLatestRequest } from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import type {
  ConditionAttribute,
  ConditionOptions,
  DataPolicy,
  MemberRoles,
  PolicyPreview,
  RoleApi,
} from './role-api'

// 预览不保存：以所选成员当前的主体属性，对手填的样例数据逐条求值，与业务服务的单对象校验同一个求值器。
const props = defineProps<{
  api: RoleApi
  policy: DataPolicy
  attributes: ConditionAttribute[]
  options: ConditionOptions
}>()
const { t } = useI18n()
const mapError = createShellErrorTip(t)

type Cell = string | number | boolean | null
const membersReq = useLatestRequest<MemberRoles[]>({ initialData: [], mapError })
const previewReq = useLatestRequest<PolicyPreview>({ mapError })
const members = computed(() => membersReq.data.value ?? [])
const membershipId = ref('')
const samples = ref<Record<string, Cell>[]>([{}])
const result = previewReq.data
const busy = previewReq.loading
const error = computed(() => previewReq.error.value ?? membersReq.error.value)

const code = (attribute: ConditionAttribute) => attribute.name.slice('resource.'.length)

onMounted(async () => {
  // 预览只需挑一个成员，取第一页足够
  const loaded = await membersReq.run(async () => (await props.api.members(1, 100)).items)
  if (loaded.ok) membershipId.value = loaded.value[0]?.membershipId ?? ''
})

// 空单元格视为属性为空，不提交
const cleaned = () =>
  samples.value.map((row) =>
    Object.fromEntries(Object.entries(row).filter(([, value]) => value !== null && value !== '')),
  )

async function run() {
  membersReq.clearError()
  result.value = null
  await previewReq.run(() => props.api.preview(props.policy, membershipId.value, cleaned()))
}

const contextLabel = (name: string) => {
  const attribute = [...props.options.subject, ...props.options.environment].find(
    (item) => item.name === name,
  )
  return attribute?.label ?? t(`role.condition.attr.${name}`)
}
const show = (value: unknown) => (Array.isArray(value) ? value.join('、') : String(value))
</script>

<template>
  <div class="preview" data-testid="condition-preview">
    <div class="head">
      <span>{{ t('role.preview.member') }}</span>
      <el-select v-model="membershipId" filterable class="member" data-testid="preview-member">
        <el-option
          v-for="member in members"
          :key="member.membershipId"
          :label="`${member.displayName}（${member.account}）`"
          :value="member.membershipId"
        />
      </el-select>
      <el-button size="small" @click="samples.push({})">{{
        t('role.preview.addSample')
      }}</el-button>
      <el-button
        size="small"
        type="primary"
        :disabled="busy || !membershipId"
        data-testid="preview-run"
        @click="run"
      >
        {{ t('role.preview.run') }}
      </el-button>
    </div>
    <table class="samples">
      <thead>
        <tr>
          <th v-for="attribute in attributes" :key="attribute.name">{{ attribute.label }}</th>
          <th>{{ t('role.preview.result') }}</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(row, index) in samples" :key="index" data-testid="preview-sample">
          <td v-for="attribute in attributes" :key="attribute.name">
            <el-select
              v-if="attribute.type === 'ltree'"
              v-model="row[code(attribute)]"
              clearable
              filterable
              size="small"
            >
              <el-option
                v-for="choice in options.departments"
                :key="choice.value"
                :label="choice.label"
                :value="choice.value"
              />
            </el-select>
            <el-input-number
              v-else-if="attribute.type === 'number'"
              v-model="row[code(attribute) as string] as number | undefined"
              :value-on-clear="null"
              size="small"
              controls-position="right"
              :data-testid="`preview-${code(attribute)}-${index}`"
            />
            <el-select
              v-else-if="attribute.type === 'boolean'"
              v-model="row[code(attribute)]"
              clearable
              size="small"
            >
              <el-option :value="true" :label="t('role.condition.true')" />
              <el-option :value="false" :label="t('role.condition.false')" />
            </el-select>
            <el-input
              v-else
              v-model="row[code(attribute) as string] as string"
              size="small"
              clearable
            />
          </td>
          <td :data-testid="`preview-result-${index}`">
            <template v-if="result">
              <el-tag v-if="result.matches[index]" type="success" size="small">
                {{ t('role.preview.hit') }}
              </el-tag>
              <el-tag v-else type="info" size="small">{{ t('role.preview.miss') }}</el-tag>
            </template>
          </td>
          <td>
            <el-button
              link
              type="danger"
              :disabled="samples.length === 1"
              @click="samples.splice(index, 1)"
            >
              {{ t('role.condition.remove') }}
            </el-button>
          </td>
        </tr>
      </tbody>
    </table>
    <ErrorAlert v-if="error" :tip="error" />
    <dl v-if="result" class="context" data-testid="preview-context">
      <template v-for="(value, name) in result.context" :key="name">
        <dt>{{ contextLabel(String(name)) }}</dt>
        <dd>{{ show(value) }}</dd>
      </template>
    </dl>
  </div>
</template>

<style scoped>
.preview {
  display: flex;
  flex-direction: column;
  gap: var(--forge-space-2);
  width: 100%;
}
.head {
  display: flex;
  gap: var(--forge-space-2);
  align-items: center;
}
.member {
  width: 200px;
}
.samples {
  border-collapse: collapse;
}
.samples th,
.samples td {
  padding: var(--forge-space-1);
  text-align: left;
}
.context {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--forge-space-1) var(--forge-space-3);
  margin: 0;
  color: var(--el-text-color-secondary);
}
.context dd {
  margin: 0;
  word-break: break-all;
}
</style>
