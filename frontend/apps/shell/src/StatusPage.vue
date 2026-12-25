<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { ResultPage } from '@crane199709/ui'
import { useShellRealm } from './shell'

defineProps<{ status: '403' | '404' }>()
const realm = useShellRealm()
const { t } = useI18n()
const router = useRouter()
</script>

<template>
  <main>
    <ResultPage :status="status">
      <el-button type="primary" @click="router.push('/')">{{
        t(realm === 'platform' ? 'result.home' : 'result.workbench')
      }}</el-button>
    </ResultPage>
  </main>
</template>
