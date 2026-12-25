<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { EmptyState, ErrorAlert, formatDateTime, useLatestRequest } from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import type {
  Dictionary,
  ItemStatus,
  DictionaryHistoryDiff,
  DictionaryHistoryItem,
  DictionaryHistoryDetail,
  DictionaryHistoryMetadata,
  ReferenceDataApi,
} from './reference-data-api'

const props = defineProps<{ api: ReferenceDataApi; dictionary: Dictionary }>()
const { t } = useI18n()
const mapError = createShellErrorTip(t)
const statusTag: Record<ItemStatus, 'success' | 'info' | 'warning'> = {
  enabled: 'success',
  disabled: 'info',
  retired: 'warning',
}

const historyReq = useLatestRequest<DictionaryHistoryMetadata[]>({ initialData: [], mapError })
const detailReq = useLatestRequest<DictionaryHistoryDetail>({ mapError })
const diffReq = useLatestRequest<DictionaryHistoryDiff>({ mapError })

const versions = computed(() => historyReq.data.value ?? [])
const detail = detailReq.data
const diff = diffReq.data
const loading = historyReq.loading
const comparing = diffReq.loading
const error = computed(() => historyReq.error.value ?? detailReq.error.value ?? diffReq.error.value)
const from = ref<number>()
const to = ref<number>()

function clearErrors() {
  historyReq.clearError()
  detailReq.clearError()
  diffReq.clearError()
}

watch(
  () => props.dictionary,
  async () => {
    detailReq.cancel()
    diffReq.cancel()
    diff.value = null
    detail.value = null
    from.value = undefined
    to.value = undefined
    historyReq.data.value = []
    clearErrors()
    const result = await historyReq.run(() => props.api.history(props.dictionary))
    if (result.ok) {
      from.value = result.value[1]?.version ?? result.value[0]?.version
      to.value = result.value[0]?.version
    }
  },
  { immediate: true },
)

async function showVersion(version: number) {
  clearErrors()
  detail.value = null
  await detailReq.run(() => props.api.historyVersion(props.dictionary, version))
}

async function compare() {
  if (from.value === undefined || to.value === undefined) return
  const fromVersion = from.value
  const toVersion = to.value
  clearErrors()
  diff.value = null
  await diffReq.run(() => props.api.historyDiff(props.dictionary, fromVersion, toVersion))
}

function resetDiff() {
  diff.value = null
  diffReq.cancel()
}

function describe(item: DictionaryHistoryItem) {
  return `${t('referenceData.dictionary.name')}：${item.name ?? t('referenceData.history.inherited')}；${t('referenceData.dictionary.sort')}：${item.sort ?? t('referenceData.history.inherited')}；${t(`referenceData.history.${item.enabled ? 'enabled' : 'disabled'}`)}`
}
</script>

<template>
  <section v-loading="loading">
    <ErrorAlert v-if="error" :tip="error" />
    <EmptyState
      v-if="!loading && !versions.length && !error"
      icon="document"
      :title="t('referenceData.history.empty')"
    />
    <el-table v-if="versions.length" :data="versions" row-key="version" data-testid="history-list">
      <el-table-column :label="t('referenceData.history.version')" width="80"
        ><template #default="{ row }">v{{ row.version }}</template></el-table-column
      >
      <el-table-column
        prop="summary"
        :label="t('referenceData.history.summary')"
        min-width="180"
        show-overflow-tooltip
      />
      <el-table-column
        :label="t('referenceData.history.actor')"
        min-width="130"
        show-overflow-tooltip
        ><template #default="{ row }"
          ><span
            :title="
              row.changedBy
                ? `${t('referenceData.history.identityId')}：${row.changedBy}`
                : undefined
            "
            >{{
              row.changedBy
                ? row.changedByName || t('referenceData.history.unknownActor')
                : t('referenceData.history.system')
            }}</span
          ></template
        ></el-table-column
      >
      <el-table-column :label="t('referenceData.history.time')" min-width="160"
        ><template #default="{ row }">{{
          formatDateTime(row.changedAt)
        }}</template></el-table-column
      >
      <el-table-column :label="t('common.actions')" width="80" fixed="right"
        ><template #default="{ row }"
          ><el-button
            link
            type="primary"
            :data-testid="`history-detail-${row.version}`"
            @click="showVersion(row.version)"
            >{{ t('referenceData.history.detail') }}</el-button
          ></template
        ></el-table-column
      >
    </el-table>
    <el-form v-if="versions.length" inline class="compare-form" @submit.prevent="compare">
      <el-form-item :label="t('referenceData.history.from')">
        <el-select v-model="from" data-testid="history-from" @change="resetDiff">
          <el-option
            v-for="version in versions"
            :key="version.version"
            :label="`v${version.version}`"
            :value="version.version"
          />
        </el-select>
      </el-form-item>
      <el-form-item :label="t('referenceData.history.to')">
        <el-select v-model="to" data-testid="history-to" @change="resetDiff">
          <el-option
            v-for="version in versions"
            :key="version.version"
            :label="`v${version.version}`"
            :value="version.version"
          />
        </el-select>
      </el-form-item>
      <el-form-item
        ><el-button
          type="primary"
          data-testid="history-compare"
          :loading="comparing"
          @click="compare"
          >{{ t('referenceData.history.compare') }}</el-button
        ></el-form-item
      >
    </el-form>
    <section v-if="diff" class="diff">
      <h3>v{{ diff.from }} → v{{ diff.to }}</h3>
      <template v-for="kind in ['added', 'removed'] as const" :key="kind">
        <h3>{{ t(`referenceData.history.${kind}`) }} · {{ diff[kind].length }}</h3>
        <el-table :data="diff[kind]" :data-testid="`history-${kind}`">
          <el-table-column
            prop="code"
            :label="t('referenceData.dictionary.code')"
            min-width="150"
            show-overflow-tooltip
          />
          <el-table-column :label="t('referenceData.history.snapshot')" min-width="280"
            ><template #default="{ row }">{{
              describe(row as DictionaryHistoryItem)
            }}</template></el-table-column
          >
        </el-table>
      </template>
      <h3>{{ t('referenceData.history.changed') }} · {{ diff.changed.length }}</h3>
      <el-table :data="diff.changed" data-testid="history-changed">
        <el-table-column
          prop="after.code"
          :label="t('referenceData.dictionary.code')"
          min-width="150"
          show-overflow-tooltip
        />
        <el-table-column :label="t('referenceData.history.before')" min-width="230"
          ><template #default="{ row }">{{ describe(row.before) }}</template></el-table-column
        >
        <el-table-column :label="t('referenceData.history.after')" min-width="230"
          ><template #default="{ row }">{{ describe(row.after) }}</template></el-table-column
        >
      </el-table>
      <EmptyState
        v-if="!diff.added.length && !diff.removed.length && !diff.changed.length"
        icon="search"
        :title="t('referenceData.history.unchanged')"
      />
    </section>
    <div v-if="detail" class="detail">
      <h3>{{ t('referenceData.history.snapshot') }} · v{{ detail.version }}</h3>
      <el-table :data="detail.snapshot" row-key="code" data-testid="history-snapshot">
        <el-table-column
          prop="code"
          :label="t('referenceData.dictionary.code')"
          min-width="150"
          show-overflow-tooltip
        />
        <el-table-column
          :label="t('referenceData.dictionary.name')"
          min-width="150"
          show-overflow-tooltip
          ><template #default="{ row }">{{
            row.name ?? t('referenceData.history.inherited')
          }}</template></el-table-column
        >
        <el-table-column :label="t('referenceData.dictionary.sort')" width="90" align="right"
          ><template #default="{ row }">{{
            row.sort ?? t('referenceData.history.inherited')
          }}</template></el-table-column
        >
        <el-table-column :label="t('referenceData.dictionary.source')" width="90"
          ><template #default="{ row }">{{
            t(`referenceData.dictionary.${row.custom ? 'custom' : 'builtin'}`)
          }}</template></el-table-column
        >
        <el-table-column :label="t('referenceData.dictionary.status')" width="90"
          ><template #default="{ row }"
            ><el-tag size="small" :type="row.enabled ? 'success' : 'info'">{{
              t(`referenceData.history.${row.enabled ? 'enabled' : 'disabled'}`)
            }}</el-tag></template
          ></el-table-column
        >
      </el-table>
      <el-alert :title="t('referenceData.history.context')" type="info" :closable="false" />
      <h3>{{ t('referenceData.history.current') }}</h3>
      <el-table :data="detail.current?.items ?? []" data-testid="history-current">
        <el-table-column
          prop="code"
          :label="t('referenceData.dictionary.code')"
          min-width="150"
          show-overflow-tooltip
        />
        <el-table-column
          prop="name"
          :label="t('referenceData.dictionary.name')"
          min-width="150"
          show-overflow-tooltip
        />
        <el-table-column
          prop="sort"
          :label="t('referenceData.dictionary.sort')"
          width="90"
          align="right"
        />
        <el-table-column :label="t('referenceData.dictionary.status')" width="90"
          ><template #default="{ row }"
            ><el-tag size="small" :type="statusTag[row.status as ItemStatus]">{{
              t(`referenceData.dictionary.statuses.${row.status}`)
            }}</el-tag></template
          ></el-table-column
        >
      </el-table>
      <h3>{{ t('referenceData.history.manifest') }}</h3>
      <el-table :data="detail.manifest?.items ?? []" data-testid="history-manifest">
        <el-table-column
          prop="code"
          :label="t('referenceData.dictionary.code')"
          min-width="150"
          show-overflow-tooltip
        />
        <el-table-column
          prop="name"
          :label="t('referenceData.dictionary.name')"
          min-width="150"
          show-overflow-tooltip
        />
      </el-table>
      <EmptyState
        v-if="!detail.current"
        icon="warning"
        :title="t('referenceData.history.unavailable')"
      />
    </div>
  </section>
</template>

<style scoped>
.compare-form {
  margin-top: var(--forge-space-4);
}
.compare-form .el-select {
  width: 100px;
}
h3 {
  margin: var(--forge-space-4) 0 var(--forge-space-3);
  font-size: var(--forge-font-size-md);
}
.detail .el-alert {
  margin-top: var(--forge-space-4);
}
</style>
