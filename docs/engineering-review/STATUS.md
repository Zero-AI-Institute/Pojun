# 工程质量审查与整改 —— 工作进度文件（STATUS）

> 本文件是持续工作进度锚点：上下文压缩、会话中断或更换开发模型后，以本文件为唯一可信进度源继续工作。每完成一个阶段必须更新本文件。

## 当前审查基准

- **仓库**：https://github.com/chu0119/Pojun（本地 D:\xiangmu\aiai\ARTEX）
- **审查起点 Commit**：`7bd23d7e`（2026-12-24）
- **整改后基准 Commit**：`dd141313`（2026-12-25，本地 main，**未推送——推送需用户确认**）

## 当前工作阶段

- [x] 阶段〇：基线核查
- [x] 阶段一：五路取证（架构/数据库/前端/部署/CI 测试）
- [x] 阶段二：PJ-001~011 逐项复核（11/11 有结论）+ 新发现 N 系列定级
- [x] 阶段三：问题分级（P0×0 / P1×9 / P2×11 / P3×8）
- [x] 阶段四：分批整改（五批+演练补丁，6 个提交全部落库）
- [x] 阶段五：验证回归（17 项检查，见 06-报告）
- [x] 交付物九件文档（本目录）
- [ ] 最终汇报（已向用户提交中文总结）

## 提交清单（全部在本地 main，未推送）

| Commit | 内容 |
|---|---|
| `e1975b40` | 批次一：PJ-001 测试隔离+PJ-004 TestMain+N-CI-1 devtest.ps1（42 文件） |
| `fd6cde8f` | 批次二：PJ-002/003 备份恢复体系（backup/restore/backup-windows+手册） |
| `bb098799` | 批次三：PJ-006 发布门禁+i18n CI 门禁+lint 增量基线+Go 工具链对齐 |
| `cdc7ec71` | 批次四：PJ-008 手册 24 处残留+卸载收口 |
| `610f8e06` | 批次五：N-FE-1/2 前端静默失败+N-ARCH-1 判定收编+六键×5 语言 |
| `dd141313` | 批次二补丁：演练暴露缺陷修复（--docker-exec+维护库 DROP+ON_ERROR_STOP） |

## 已完成事项

- 复核确认并修复：PJ-001/002/003/004/006/008 + N-CI-1/2/4 + N-FE-1/2 + N-ARCH-1（P1 级 9 项全闭环）
- PJ-005/007/009/010/011 复核有结论（P2/P3：门禁类已建，治理类入 08-计划）
- 阶段五验证 17 项：Go build/vet 零发现；全模块 `-p 1` 新鲜库回归绿；备份→恢复真实演练闭环（84 表双向核对+负路径拒绝）；web 五项绿（lint 200<203）；compose 四断言过；脚本/工作流语法全过
- 未验证项如实登记（06 §四）：真实 tag 发布、Windows Docker 端到端备份、CI 实跑、--as-postgres 分支实测

## 待处理事项（移交 08-后续技术债务治理计划.md）

- PJ-007 存量 203 err 分族清零（增量门禁已锁死只许减，现 200）
- PJ-010 测试基建统一（internal/testutil）；PJ-011 前端组件测试（vitest+testing-library）
- god package 拆分 / 全局回调注入改造 / 版本化迁移 / api_key 静态加密 / 日志轮转（08 §4-§6）
- 工作区卫生：.gitignore 追加 dist/ 与旧名二进制（08 §8，未执行——等用户确认）

## 已确认问题数量

- P0×0、P1×9、P2×11、P3×8（详见 03-问题清单与优先级.md）

## 已修复问题数量

- P1×9 全部 + P2×3（PJ-004、N-CI-2、PJ-007 门禁化）+ P3×1（N-CI-4）+ 演练暴露 2 项（docker 路径/维护库 DROP）= **15 项**

## 未验证问题

- 见 06-报告 §四（5 项，均已注明原因）

## 当前阻塞事项

- 无（工程审查 7 提交+PR171 合并已于 2026-12-28 推送远程，a1411f41）。

## 待办总清单（2026-12-29 盘点；A 组 P1×4+P2×4 已于 4e07a698 实施推送，其余未实施）

### A. 公开版同款 bug（内部版已修，公开版 9 项待修，约 5-7 人日）
| 级 | bug | 公开版位置 | 内部版修复来源 |
|---|---|---|---|
| P1 | 报告预览重复计数（与导出口径不一致） | server/server.go:5436 | d6f3b1d0 |
| P1 | manual finish 后 reopen 永久 409（settling 不清） | server/engine_timeout.go:408-415 + task_finish.go:81 | 8b582652 |
| P1 | 模型超时一把尺子（首包=流空闲，慢模型误杀） | agent/provider.go:748-750 | 8b582652 |
| P1 | 启动期 DB 未就绪即退出（systemd 不自愈，issue#97 同款） | cmd/pojun/main.go:159-161 | b5b9002d |
| P2 | 登录错误直显 err.message（账号态泄露） | web login/page.tsx:86-96 | 1ca14c3d |
| P2 | 主题切换乐观提交丢偏好 | theme-switcher.tsx:19-20 | c9ae6912 |
| P2 | 窄屏页签条溢出不可滚动 | findings/page.tsx:869 + llm/page.tsx:453 | 526b58e9 |
| P2 | LLM 额度标签未本地化 | quota.tsx:134 | d6f3b1d0 |
| P3 | 前缀链接漏 withBase+尾斜杠 | search-dialog.tsx:109、base-path.ts:13 | b5b9002d |

### B. 已批准移植批次（v0.12.76-78，按 21 提交判定修订后）
**进度 2026-12-29（更新）**：批次一止血 7 项全部完成推送（2cfcc6e8）；**批次二完成推送（3b84eae8）**——终态意图软删除三状态（SoftDeleteIntent 白名单+task_control cancel 守卫：终态允许软删/hard 拒绝引导、retireIntent 放开 exhausted/blocked+工具描述、sessions-tab 前端终态删除入口+真删禁用强制 soft）；判重部分（FindSimilarRecentDoneIntent）按修订改以 v82 终态为基准，随批次三后实施；批次三/四/五待实施。回归全绿：TestCancelIntentAllowsTerminalStatesSoftOnly 7 子测试+TestRetireIntentAllowsTerminalStates+tsc。**批次三完成推送（a32caaa0，+998 行）**——B2 意图停滞看门狗（db/server intent_stall.go，去租约分支，intent_stall_minutes 默认 120 已接 settings API）、A3 压缩守卫三件套（compaction_guard.go v82 mutex 版+五点接线）、B3 诊断滚动快照（diagnostics_rollup.go，公开版去 AIMD 字段+stalled_intents 依赖 B2）+异常退出 incident 归档；三套测试全搬全绿。**批次四完成推送（014d2f2b）**——AIMD v93 状态机（engine_aimd.go，作用面=任务准入并发 EffectiveConcurrencyLimit 叠乘下限 1）+冷启动预热（默认 0 关，env 可调）+压力源接线（llmpool 链耗尽/MCP fork 失败）+AIMD 回归测试；**A 类下放完成**——API 统一压缩/ETag（api_compress.go+api.ts ETag LRU 缓存）+任务列表 goals/findings 排序（compareTasks 交叉相乘+严重度加权+SortableTaskHead center）。**批次五 C1 完成落码**——task_delivery_gate.go 四项门禁+evidence-freeze 冻结清单+db/task_delivery.go 查询辅助（公开版无 finding_verifications → independent_review 降级省略）+路由接线。批次三已推送（a32caaa0）。**待实施**：B 类可选（Chunk 自愈/vulnintel recent N 天/目标预检/根因合并 CLI）、08 技术债全套、内部版 v0.12.93 判定中的 A 类待实施项。回归验证进行中。
- 批次一止血：A4 MCP 退避 1h / A5 ClaimIntent 清残留+快照 RunningIntents / A6 systemd 600s/4+RestartSteps / B7 mihomo AVX2 / B8 add_hint 降级（公开版 tools.go:2796 同款硬拒）/ A2 三表保留 14 天（正对 retention 全关）/ v0.12.77 注释澄清 —— 5-6 人日
- 批次二：终态意图软删除（stopped/exhausted/blocked 三状态+task_control+retireIntent+sessions-tab+提示词）；判重部分改以 v82 终态为基准 —— 3-4 人日
- 批次三：A3 压缩守卫（**必须 v82 mutex 重写版**，旧 channel 版 resize 死锁）/ B2 意图停滞看门狗 120min（公开版无租约，比内部版更必要）/ B3 诊断滚动快照+run.marker —— 3-4.5 人日
- 批次四：B1 AIMD+A7 预热（**必须以 v93 终态为基准**：槽位≤2×workers/15s 冷却合并/worker 地板/公平闸条件/drainGrace 按任务；需先做挂载点设计决策）—— 5.5-8 人日
- 批次五：C1 交付门禁（四项+复核项降级口径需产品决策，配套 v93 复核预算）+ B9 前端 —— 4-5.5 人日

### C. 新功能下放（判定完成未实施）
- A 类：API gzip+ETag/304（server/api_compress.go 自包含，2-3 人日）；任务列表 goals/findings 排序（compareTasks 加 case，0.5 人日）
- B 类可选：Chunk 自愈（0.5）/ vulnintel recent N 天（0.5-1）/ 目标不可达异步预检（1-2）/ findings 根因自动合并 CLI（2-4，依赖 AutoMergeCompatible）

### D. 工程审查技术债（08-计划）
PJ-007 Biome 存量 200 err 分族清零；PJ-010 testutil 统一；PJ-011 前端组件测试第一步；server/db god package 拆分；21+ 全局 Fn 注入改造；版本化迁移工具；api_key 静态加密；retention 默认值+磁盘水位告警；日志轮转+hostd StartLimit 对齐；前端 fmtTime/api.ts 拆分/overview-tab 裸中文 i18n；.gitignore 工作区卫生。

### E. 历史遗留（更早批次登记，未实施）
批五清单：dedup 链 #4→#7 + v0.12.63 剩余 A 类（被动流量分析九件套/结构化 reproduction/报告流量插图/事实回验/代码审计/被动信号注入/拒答链转移）；P2×8：池沿用激活参数/工作记忆纪律/回退补写退避/续杯 criteria/重复检测累计+豁免/回执完整性/deny 文案/任务形态通用化/目标痕迹台账/只读模式/reporter 只读校正/预设扩展。

### F. 等外部输入（不能单方推进）
#169-1 归档失败（等报告者贴日志）；#165 主体漂移（等资产样例）；#170 计划任务（需先出 cron×授权窗口设计）；批次四挂载点设计决策；DOCKERHUB_TOKEN 更新后重跑 v0.4.145 docker job（用户侧）；120 服务器公网部署接管（用户侧）。

## 下一步工作计划

1. 用户确认后推送 `e1975b40..dd141313` 到 origin/main
2. 推送后观察下一次 tag 发布的 backend-tests 门禁 job
3. 按 08-计划第一期推进（前端组件测试第一步 + Biome 族 1-3 + testutil 统一 + .gitignore 卫生）
