# Issue tracker: Local Markdown

本仓库的需求规格和工单以本地 Markdown 文件的形式存放在 `.scratch/` 下。

## 文件约定

- 每个特性独立建目录：`.scratch/<feature-slug>/`
- 需求规格文件：`.scratch/<feature-slug>/spec.md`
- 实施工单：每张工单单独一个文件，位于 `.scratch/<feature-slug>/issues/<NN>-<slug>.md`，从 `01` 开始编号，不合并为单个总工单文件
- 分诊状态记录在工单顶部附近的 `Status:` 行（标签取值见 `docs/agents/triage-labels.md`）
- 评论与讨论历史追加到文件底部的 `## Comments` 标题下

## 当技能要求“发布到工单系统”时

在 `.scratch/<feature-slug>/` 下创建对应文件（目录不存在时自动创建）。

## 当技能要求“读取相关工单”时

直接读取指定路径的文件（用户通常会提供路径或工单编号）。

## Wayfinding 操作

供 `/wayfinder` 使用。**地图（map）** 为单个文件，每张**子工单（child）** 为独立文件。

- **地图**：`.scratch/<effort>/map.md`（正文包含 Notes / Decisions-so-far / Fog）。
- **子工单**：`.scratch/<effort>/issues/NN-<slug>.md`，从 `01` 开始编号，正文写明待解决的问题。顶部使用 `Type:` 行记录类型（`research`/`prototype`/`grilling`/`task`），使用 `Status:` 行记录状态（`claimed`/`resolved`）。
- **阻塞依赖**：顶部使用 `Blocked by: NN, NN` 行声明依赖；当所列全部工单均为 `resolved` 时解除阻塞。
- **待处理前沿（Frontier）**：扫描 `.scratch/<effort>/issues/` 中未解决、未阻塞且未认领的工单，按编号最小者优先。
- **认领（Claim）**：开始处理前将状态设为 `Status: claimed` 并保存。
- **解决（Resolve）**：在 `## Answer` 标题下追加结论，将状态改为 `Status: resolved`，然后在 `map.md` 的 `## Decisions so far` 标题下追加一条上下文索引（要点摘要 + 文件链接）。
