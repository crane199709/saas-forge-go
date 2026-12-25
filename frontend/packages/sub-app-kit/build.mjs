import { chmod, copyFile, cp, mkdir, readFile, rm, writeFile } from 'node:fs/promises'
import { build } from 'vite'
import vue from '@vitejs/plugin-vue'
import ts from 'typescript'

await rm('dist', { recursive: true, force: true })
// 将仓库内共享版本快照打入 Vite 入口；发布包不能再读取 Shell 的 package.json。
for (const entry of ['vite', 'dev-host']) {
  await build({
    configFile: false,
    plugins: [vue()],
    build: {
      emptyOutDir: false,
      lib: { entry: `src/${entry}.ts`, formats: ['es'], fileName: () => `${entry}.js` },
      rolldownOptions: {
        external: (id) => !id.startsWith('.') && !id.startsWith('/') && !id.startsWith('\0'),
      },
    },
  })
}
// Vue 样式抽取后显式载入，消费者无需额外记住一个 CSS 入口。
await writeFile(
  'dist/dev-host.js',
  `import './sub-app-kit.css'\n${await readFile('dist/dev-host.js', 'utf8')}`,
)
await mkdir('dist/bin', { recursive: true })
// stylelint 在 Node 中直接加载配置，不经 Vite；与 bin 一样只做类型擦除。
for (const name of ['bin/create', 'bin/lint', 'bin/rules', 'src/stylelint']) {
  const source = await readFile(`${name}.ts`, 'utf8')
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: {
      target: ts.ScriptTarget.ES2022,
      module: ts.ModuleKind.ESNext,
      rewriteRelativeImportExtensions: true,
    },
  })
  const output = `dist/${name.replace(/^src\//, '')}.js`
  await writeFile(output, outputText)
  if (name.startsWith('bin/')) await chmod(output, 0o755)
}
// 规范只在仓库 docs/standards 维护；生成器在发布模式下从这份副本复制进新工程。
await mkdir('dist/standards', { recursive: true })
await copyFile('../../../docs/standards/sub-app.md', 'dist/standards/sub-app.md')
// 模板文件随发布包一起分发；create.js 在源码与发布两种模式下统一读取 ../templates。
await cp('templates', 'dist/templates', { recursive: true })
// 格式规则同理：只维护 frontend/.prettierrc.json 一份，生成器从这份副本复制。
await copyFile('../../.prettierrc.json', 'dist/prettierrc.json')

// 生成器与发布包一起携带 Shell 的精确版本，仓库外不访问源码目录。
const shell = JSON.parse(await readFile('../../apps/shell/package.json', 'utf8'))
const kit = JSON.parse(await readFile('package.json', 'utf8'))
const versions = {
  ...shell.dependencies,
  ...shell.devDependencies,
  // 与 bin/create.ts 的 KIT_TOOLS 一致：Shell 不依赖的构建与走查工具。
  ...Object.fromEntries(
    ['@module-federation/vite', '@playwright/test', 'postcss-html', 'prettier', 'stylelint'].map(
      (name) => [name, kit.devDependencies[name]],
    ),
  ),
  ...Object.fromEntries(
    ['@crane199709/sdk', '@crane199709/ui', '@crane199709/sub-app-kit'].map((name) => [
      name,
      kit.version,
    ]),
  ),
}
await writeFile('dist/versions.json', `${JSON.stringify(versions, null, 2)}\n`)
